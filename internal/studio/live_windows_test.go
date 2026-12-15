package studio

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"voodoo/internal/e2e/testdata/livechrome"
)

// Opt in with VOODOO_LIVE_TEST=1 on an idle host with Chrome installed.
// The test server owns all data, command callbacks and WebSocket clients.
func TestStudioBrowser(t *testing.T) {
	if os.Getenv("VOODOO_LIVE_TEST") != "1" {
		t.Skip("requires idle Chrome")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	backend := testBackend()
	var noTargets, recording atomic.Bool
	startTrace := make(chan struct{})
	available := backend.Targets
	backend.Targets = func(ctx context.Context) ([]Target, error) {
		if noTargets.Load() {
			return nil, nil
		}
		return available(ctx)
	}
	backend.Command = func(ctx context.Context, op, target string, data json.RawMessage) (any, error) {
		switch op {
		case "trace.start":
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-startTrace:
				recording.Store(true)
			}
		case "trace.stop":
			recording.Store(false)
		case "trace.snapshot":
		case "shader.inspect", "watch.status":
			return []any{}, nil
		default:
			return nil, fmt.Errorf("unexpected command %s", op)
		}
		return map[string]any{"recording": recording.Load()}, nil
	}
	s := start(t, backend)
	p := livechrome.Start(t, ctx, "--headless=new", "--disable-gpu").Page
	const monitor = `window.studioErrors=0;
		addEventListener("error", () => window.studioErrors++);
		addEventListener("unhandledrejection", () => window.studioErrors++);`
	if err := p.Call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]string{"source": monitor}, nil); err != nil {
		t.Fatal(err)
	}
	if err := p.Call(ctx, "Page.navigate", map[string]string{"url": s.URL}, nil); err != nil {
		t.Fatal(err)
	}
	wait := func(expr string) {
		t.Helper()
		deadline := time.Now().Add(6 * time.Second)
		for {
			raw, err := p.Eval(ctx, expr)
			if err == nil && string(raw) == "true" {
				return
			}
			if time.Now().After(deadline) || ctx.Err() != nil {
				t.Fatalf("Studio condition failed %s: %s %v", expr, raw, err)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	click := func(selector string) {
		t.Helper()
		for _, expr := range []string{"!!document.querySelector(%q) && !document.querySelector(%[1]q).disabled", "(document.querySelector(%q).click(),true)"} {
			wait(fmt.Sprintf(expr, selector))
		}
	}
	wait(`!!document.querySelector("#login") && document.readyState==="complete"`)
	login := func(token string) {
		t.Helper()
		expr := fmt.Sprintf(`(document.querySelector("#token").value=%q,document.querySelector("#login").requestSubmit(),true)`, token)
		if raw, err := p.Eval(ctx, expr); err != nil || string(raw) != "true" {
			t.Fatal("login form unavailable")
		}
	}
	login("invalid-fixture")
	wait(`document.querySelector("#login-error").textContent.includes("Invalid") && !document.querySelector("#token").value`)
	login(s.Token)
	wait(`document.querySelector("#status").textContent==="Live" && document.querySelector("#targets button")?.textContent.includes("<script>") && !document.querySelector("#targets script")`)
	s.Publish(Event{Kind: "bus", Target: "self", Name: "first.event"})
	wait(`document.querySelector("#bus-log").textContent.includes("first.event")`)
	s.mu.Lock()
	for _, closeStream := range s.clients {
		if closeStream != nil {
			closeStream()
		}
	}
	s.mu.Unlock()
	// The stream is detached. The short replay buffer should fill the gap
	// without duplicating the first event, even with a fast reconnect.
	s.Publish(Event{Kind: "bus", Target: "self", Name: "second.event"})
	wait(`document.querySelector("#status").textContent==="Live" && document.querySelectorAll("#bus-log details").length===2`)
	s.Publish(Event{Kind: "mcp", Name: "fixture.call", Status: "ok"})
	for _, width := range []int{1152, 360, 320} {
		if err := p.Call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": width, "height": 768, "deviceScaleFactor": 1, "mobile": false}, nil); err != nil {
			t.Fatal(err)
		}
		for _, panel := range []string{"activity", "drivers", "graph", "wire", "branches", "mods", "mcp", "blueprint", "trace", "shader"} {
			t.Logf("checking %s at %dpx", panel, width)
			click("[data-panel=" + panel + "]")
			wait(fmt.Sprintf(`document.querySelectorAll("section:not([hidden])").length===1 && !document.querySelector("#panel-%s").inert && !document.querySelector("#panel-%[1]s").hidden`, panel))
			switch panel {
			case "activity":
				click("#watch-status")
				wait(`document.querySelector("#watch-state").textContent==="No active watch"`)
			case "graph":
				wait(`!!document.querySelector('#nodes [title="button"]')`)
			case "drivers":
				wait(`document.querySelector("#driver-state").textContent.startsWith("Updated ") && document.querySelector("#driver-list").textContent.includes("No universal drivers")`)
			case "wire":
				wait(`(document.querySelector("#hex").value="08 15", document.querySelector("#format").value="protobuf",document.querySelector("#decode").requestSubmit(),true)`)
				wait(`document.querySelector("#decoded").textContent.includes("protobuf:")`)
			case "branches":
				if width == 1152 {
					click("#branch-list button")
					click("#accept")
					wait(`document.querySelector("#feedback").textContent==="Branch checked out"`)
				}
			case "mods":
				click("#mod-list button")
				wait(`(document.querySelector("dialog").close("cancel"),true)`)
				wait(`document.querySelectorAll("#mod-list button").length===2`)
			case "mcp":
				wait(`document.querySelector("#mcp-log").textContent.includes("fixture.call")`)
			case "blueprint":
				wait(`!document.querySelector("#bp-apply").disabled && document.querySelector("#bp-manifest").textContent.includes("studio-signal")`)
			case "trace":
				wait(`!document.querySelector("#trace-start").disabled && document.querySelector("#trace-state").textContent==="Idle"`)
				click("#trace-start")
				wait(`document.querySelector("#trace-start").disabled && document.querySelector("#trace-stop").disabled && document.querySelector("#trace-state").textContent==="Starting…"`)
				select {
				case startTrace <- struct{}{}:
				case <-ctx.Done():
					t.Fatal("trace command missing")
				}
				wait(`document.querySelector("#trace-state").textContent==="Recording" && document.querySelector("#trace-events").textContent.includes("Listening")`)
				click("#trace-stop")
				wait(`document.querySelector("#trace-state").textContent==="Idle" && document.querySelector("#trace-events").textContent.includes("No recorded events")`)
			case "shader":
				click("#shader-inspect")
				wait(`document.querySelector("#shader-count").textContent==="0 canvases"`)
			}
			wait(`window.studioErrors===0 && document.documentElement.scrollWidth<=window.innerWidth && document.querySelector('nav [aria-current=page]').getBoundingClientRect().right<=innerWidth`)
		}
	}
	click("[data-panel=wire]")
	s.Publish(Event{Kind: "wire", Target: "self", Name: "example.pb", Data: json.RawMessage(`{"format":"protobuf","base64":"CBU="}`)})
	wait(`document.querySelector("#frames").options.length===2`)
	wait(`(()=>{const frame=document.querySelector("#frames"); frame.selectedIndex=1;frame.dispatchEvent(new Event("change"));return document.querySelector("#file-info").textContent.includes("example.pb")})()`)
	noTargets.Store(true)
	click("#reload")
	wait(`document.querySelector("#scope").disabled && !document.querySelector("#dump").textContent && document.querySelector("#frames").disabled`)
	click("[data-panel=mods]")
	wait(`document.querySelector("#mod-list").textContent.includes("No active mods")`)
	click("#logout")
	wait(`document.readyState==="complete" && !document.querySelector("#gate")?.hidden && document.querySelector("#studio")?.hidden && !document.querySelector("#token")?.value`)
	login(s.Token)
	wait(`window.studioErrors===0 && document.querySelector("#status").textContent==="Live" && document.querySelector("#scope").disabled && document.querySelector("#bus-log .log").childElementCount>1`)
	wait(`document.querySelector("#targets").textContent.includes("voodoo scan") && document.querySelector("#watch-status").disabled`)
	for _, step := range []struct{ key, panel, check string }{
		{"ArrowRight", "drivers", `document.querySelector("#driver-events").textContent.includes("No driver events")`},
		{"ArrowRight", "graph", `document.querySelector("#copy-node").disabled`},
		{"End", "shader", `document.querySelector("#shader-inspect").disabled && document.querySelector("#shader-stage").disabled`},
		{"ArrowLeft", "trace", `document.querySelector("#trace-start").disabled && document.querySelector("#trace-window").disabled`},
		{"ArrowUp", "blueprint", `document.querySelector("#bp-apply").disabled && document.querySelector("#bp-manifest").textContent.includes("Connect")`},
		{"Home", "activity", `document.querySelector("#watch-status").disabled`},
	} {
		if _, err := p.Eval(ctx, fmt.Sprintf(`document.activeElement.dispatchEvent(new KeyboardEvent("keydown",{key:%q,bubbles:true}))`, step.key)); err != nil {
			t.Fatal(err)
		}
		wait(fmt.Sprintf(`document.activeElement.dataset.panel===%q && !document.querySelector("#panel-%s").hidden && document.documentElement.scrollWidth<=innerWidth && window.studioErrors===0 && (%s)`, step.panel, step.panel, step.check))
	}
	if err := p.Call(ctx, "Page.navigate", map[string]string{"url": "about:blank"}, nil); err != nil {
		t.Fatal(err)
	}
	wait(`location.href==="about:blank" && document.readyState==="complete"`)
}
