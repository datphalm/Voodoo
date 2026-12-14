package session

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/diff"
	"voodoo/internal/e2e/testdata/livechrome"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/shader"
	"voodoo/internal/target"
	"voodoo/internal/testdata/winfixture"
	"voodoo/internal/trace"
	"voodoo/internal/watch"
	"voodoo/internal/wish"
)

func TestLiveSession(t *testing.T) {
	if os.Getenv("VOODOO_LIVE_TEST") != "1" {
		t.Skip("requires installed Chrome")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	b := livechrome.Start(t, ctx, "--window-position=-16000,-16000", "--disable-background-timer-throttling", "--disable-renderer-backgrounding", "--disable-backgrounding-occluded-windows")
	c := testControl{t, hostAt(t, target.DataDir()), "chrome:isolated"}
	h := c.h
	tab := b.Session.TabID
	query := Request{Tab: tab, Selector: "button"}
	nodes := c.call("graph.query", query).([]graph.Node)
	if len(nodes) != 1 || nodes[0].Name != "Save" {
		t.Fatal(nodes)
	}
	node := nodes[0].ID
	c.reject("graph.query", Request{Tab: "wrong-tab"})
	if result, err := h.backend().Targets(ctx); err != nil || len(result) != 1 || result[0].ID != c.key {
		t.Fatal(result, err)
	}
	if _, err := h.backend().Graph(ctx, "absent"); err == nil {
		t.Fatal("missing target")
	}
	c.call("studio.start", Request{})
	c.call("trace.start", Request{Tab: tab})
	c.call("graph.invoke", Request{Node: node, Name: "setText", Value: raw("Applied")})
	if got := c.call("graph.read", Request{Node: node, Name: "text"}).(graph.StateCell); string(got.Value) != `"Applied"` {
		t.Fatal(got)
	}
	c.call("graph.write", Request{Node: node, Name: "text", Value: raw("Confirmed")})
	c.reject("graph.invoke", Request{Node: node, Name: "unknown"})
	c.call("ghost.cdp", Request{Action: "key", Name: "ArrowRight"})
	c.call("ghost.cdp", Request{Action: "click", Config: raw(map[string]int{"x": 12, "y": 12})})
	evalPage(t, b, `document.querySelector("button").textContent`, `"Confirmed"`)
	snap := c.call("trace.stop", Request{}).(trace.TraceSession)
	if len(snap.Hints) < 1 || len(snap.Events) < 2 {
		t.Fatal("missing deterministic trace", len(snap.Hints), len(snap.Events))
	}
	if _, err := h.studioAPI(ctx, "trace.wish", c.key, raw(map[string]uint64{"event": snap.Hints[0].Event})); err != nil {
		t.Fatal(err)
	}
	spec := wish.Spec{ID: "owned", Target: "chrome", Action: "graph.write", Name: "text", Selector: "button", Value: raw("Wish")}
	manifest := c.call("wish.compile", Request{Config: raw(spec)}).(map[string]string)["manifest"]
	c.call("wish.verify", Request{Value: raw(manifest)})
	evalPage(t, b, `document.querySelector("button").textContent`, `"Confirmed"`)
	deep := modpkg.DeepRequest{Target: c.key, Tab: tab, Name: "baseline", Anchors: modpkg.Anchors{Selectors: []string{"button"}}}
	if _, err := h.run(ctx, "heal.deep", raw(deep)); err != nil {
		t.Fatal(err)
	}
	evalPage(t, b, `window.__owned = 1; true`, "true")
	c.call("branch.list", Request{Scope: Scope{Browser: diff.Browser{Globals: []string{"__owned"}}}})
	c.call("branch.fork", Request{Name: "next"})
	evalPage(t, b, `window.__owned=2`, "2")
	c.call("branch.checkout", Request{Name: "main"})
	evalPage(t, b, "__owned", "1")
	c.call("branch.checkout", Request{Name: "next"})
	evalPage(t, b, "__owned", "2")
	if out := c.call("graph.watch", Request{DurationMS: 20, Selector: "#unrelated"}).([]graph.Event); len(out) != 0 {
		t.Fatal(out)
	}
	evalPage(t, b, `window.__change=setInterval(()=>{document.querySelector("button").title=String(performance.now())},50);true`, "true")
	ev := c.call("graph.watch", Request{Limit: 1, DurationMS: 2500, Selector: "button[title]"}).([]graph.Event)
	evalPage(t, b, `clearInterval(window.__change);true`, "true")
	if len(ev) != 1 || ev[0].Diff == nil || !bytes.Contains(raw(ev[0].Diff), []byte(`"title"`)) {
		t.Fatal("watch miss", ev)
	}
	c.call("undo.target", Request{})
	evalPage(t, b, `document.querySelector("button").textContent`, `"Save"`)
	evalPage(t, b, "__owned", "1")
	testLiveShader(t, c, b)
	testPackageStack(t, c, b)
	testLiveWatch(t, c, b)
	testCommands(t, c, b)
	c.call("undo.all", Request{})
	c.call("studio.stop", Request{})
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	if claims, err := journal.Default().Pending(ctx); err != nil || len(claims) > 0 {
		t.Fatal("unreleased receipts", len(claims), err)
	}
}

func evalPage(t *testing.T, b *livechrome.Browser, expr, want string) {
	t.Helper()
	v, err := b.Page.Eval(t.Context(), expr)
	if err != nil || string(v) != want {
		t.Fatalf("%s: %s, want %s (%v)", expr, v, want, err)
	}
}

func testLiveShader(t *testing.T, c testControl, b *livechrome.Browser) {
	c.call("shader.install", Request{Tab: b.Session.TabID})
	evalPage(t, b, `window.ctx=document.body.appendChild(document.createElement("canvas")).getContext("2d");ctx.fillRect(1,1,3,3);true`, "true")
	canvases := c.call("shader.inspect", Request{}).([]shader.CanvasContextInfo)
	if len(canvases) != 1 || canvases[0].Kind != "2d" || canvases[0].Draws == 0 {
		t.Fatal(canvases)
	}
	id := canvases[0].ID
	c.reject("shader.patch", Request{Config: raw("wrong")})
	c.reject("shader.patch", Request{Config: raw(shader.ShaderPatch{Mod: "@rule/owner"})})
	c.reject("shader.patch", Request{Config: raw(shader.ShaderPatch{Mod: "test", Canvas: id, Pass: "bad"})})
	c.call("shader.patch", Request{Config: raw(shader.ShaderPatch{Mod: "test", Canvas: id, Pass: "crt"})})
	c.call("shader.undo", Request{Name: "test"})
	w := c.h.work[c.key]
	r := runtime.Rule{Action: "shader", Name: "owned", Args: fmt.Sprintf(`{"canvas":%q,"pass":"thermal"}`, id)}
	run, undo, err := w.bindAction(t.Context(), "owner", r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := run(t.Context(), "owner", r, graph.Event{}); err != nil {
		t.Fatal(err)
	}
	c.reject("shader.undo", Request{})
	if err := undo(t.Context()); err != nil {
		t.Fatal(err)
	}
	c.call("shader.undo", Request{})
	c.call("shader.undo", Request{})
	release, err := w.actions()["shader.install"].Run(t.Context(), "capture", runtime.Rule{}, graph.Event{})
	if err != nil {
		t.Fatal(err)
	}
	if err := release(t.Context()); err != nil || w.shader != nil {
		t.Fatal("auto-release", err)
	}
	for _, arg := range []string{`{"action":"key","name":"ArrowRight"}`, `{"action":"text","name":"test"}`, `{"action":"click","x":8,"y":8}`} {
		ghost := runtime.Rule{Action: "ghost", Args: arg}
		post, _, err := w.bindAction(t.Context(), "input", ghost)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = post(t.Context(), "input", ghost, graph.Event{}); err != nil {
			t.Fatal(err)
		}
	}
	c.call("undo.target", Request{})
}

func loadRequest(t *testing.T, b *livechrome.Browser, id string) cdp.InstallRequest {
	t.Helper()
	pkg, err := modpkg.Load(t.Context(), filepath.Join("..", "..", "mods", id), nil)
	if err != nil {
		t.Fatal(err)
	}
	return cdp.InstallRequest{Record: modpkg.AppliedRecord("chrome", true, target.ModeCDP, pkg), Tab: b.Session.TabID, Browser: true}
}

func testPackageStack(t *testing.T, c testControl, b *livechrome.Browser) {
	t.Helper()
	ctx := t.Context()
	apply := func(r cdp.InstallRequest, ok bool) *target.InjectResult {
		t.Helper()
		v, err := c.h.run(ctx, "apply", raw(r))
		if (err == nil) != ok {
			t.Fatalf("%s expected success %v: %v", r.Record.ModID, ok, err)
		}
		if !ok {
			return nil
		}
		return v.(*target.InjectResult)
	}
	dir := t.TempDir()
	write := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	const manifest = `[mod]
id = "replace"
name = "Replacement"
version = "1.0.0"
schema = 3
entry = "mod.js"
targets = ["chrome"]
capabilities = ["dom", "graph", "relay", "room"]

[rules.room]
trigger = "apply"
action = "relay.serve"
`
	write("mod.toml", manifest)
	write("mod.js", `voodoo.style(":root { --owned: original }")`)
	loaded, err := modpkg.Load(ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	repl := cdp.InstallRequest{Record: modpkg.AppliedRecord("chrome", true, target.ModeCDP, loaded), Tab: b.Session.TabID, Browser: true}
	if out := apply(repl, true); out.Endpoints["relay"] == "" {
		t.Fatal("missing relay")
	}
	const style = `getComputedStyle(document.documentElement).getPropertyValue('--owned').trim()`
	evalPage(t, b, style, `"original"`)
	write("mod.js", `throw Error("replacement rejected")`)
	apply(repl, false)
	evalPage(t, b, style, `"original"`)
	write("mod.js", `voodoo.style(":root { --owned: replacement }")`)
	apply(repl, true)
	evalPage(t, b, style, `"replacement"`)
	c.call("undo.mod", Request{Name: "replace"})
	evalPage(t, b, style, `""`)
	c.call("relay.serve", Request{})
	apply(repl, false)
	evalPage(t, b, style, `""`)
	c.call("relay.leave", Request{})
	c.call("undo.target", Request{})
	first := loadRequest(t, b, "live-api-bridge")
	bad := first
	bad.Record.ModID = "wrong"
	apply(bad, false)
	bad.Record.ManifestPath += ".missing"
	apply(bad, false)
	if out := apply(first, true); out.Endpoints["expose"] == "" {
		t.Fatal("missing exposed endpoint")
	}
	c.reject("expose.stop", Request{})
	c.reject("uia.query", Request{PID: uint32(b.Session.PID), Limit: 10})
	second := loadRequest(t, b, "time-sandbox")
	bad = second
	bad.Tab = "wrong"
	apply(bad, false)
	bad = second
	bad.URL = b.URL
	apply(bad, false)
	apply(second, true)
	c.call("intercepts", Request{Action: "list"})
	c.reject("watch.start", Request{Config: raw(watch.WatchRule{Mods: []watch.Mod{{Path: first.Record.ManifestPath}}})})
	if mods := c.call("mods", Request{}).([]runtime.ModMeta); len(mods) != 2 {
		t.Fatal(mods)
	}
	apply(second, true)
	c.call("undo.mod", Request{Name: first.Record.ModID})
	c.call("undo.mod", Request{Name: second.Record.ModID})
	c.reject("undo.mod", Request{Name: first.Record.ModID})
	c.call("undo.target", Request{})
	multi := loadRequest(t, b, "multiverse-sandbox")
	if out := apply(multi, true); out.Endpoints["replay"] == "" {
		t.Fatal("missing replay endpoint")
	}
	c.call("undo.mod", Request{Name: multi.Record.ModID})
	c.call("undo.target", Request{})
}

func testLiveWatch(t *testing.T, c testControl, b *livechrome.Browser) {
	t.Helper()
	req := loadRequest(t, b, "live-api-bridge")
	two := loadRequest(t, b, "time-sandbox")
	local, err := filepath.Abs(filepath.Join("..", "..", "mods", "window-portal"))
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range []any{true, watch.WatchRule{Mods: []watch.Mod{{Path: local}}}, watch.WatchRule{Mods: []watch.Mod{{Path: two.Record.ManifestPath, Locked: true}}}, watch.WatchRule{}, watch.WatchRule{Mods: make([]watch.Mod, 65)}, watch.WatchRule{Mods: []watch.Mod{{Path: "relative"}}}, watch.WatchRule{Mods: []watch.Mod{{Path: filepath.Join(t.TempDir(), "missing")}}}} {
		c.reject("watch.start", Request{Config: raw(cfg)})
	}
	start := Request{Tab: b.Session.TabID, Config: raw(watch.WatchRule{Mods: []watch.Mod{{Path: req.Record.ManifestPath}, {Path: two.Record.ManifestPath}}})}
	c.call("watch.start", start)
	c.reject("watch.start", start)
	for end := time.Now().Add(8 * time.Second); ; {
		states := c.call("watch.status", Request{}).([]watch.WatchState)
		if len(states) != 1 {
			t.Fatal(states)
		}
		if states[0].Status == "attached" {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("watch attach: %+v", states)
		}
		time.Sleep(25 * time.Millisecond)
	}
	if _, err := c.h.run(t.Context(), "apply", raw(req)); err == nil {
		t.Fatal("replaced watch-owned package")
	}
	if snap := string(raw(c.call("top", Request{}))); !strings.Contains(snap, "attached") || !strings.Contains(snap, "time-sandbox") {
		t.Fatal("missing dashboard watch")
	}
	c.call("watch.remove", Request{Name: req.Record.ModID})
	c.call("undo.mod", Request{Name: two.Record.ModID})
	if got := c.call("watch.status", Request{}).([]watch.WatchState); len(got) != 0 {
		t.Fatal(got)
	}
	c.call("undo.target", Request{})
}

func testCommands(t *testing.T, c testControl, b *livechrome.Browser) {
	ctx := t.Context()
	site := httptest.NewServer(http.FileServer(http.Dir(filepath.Join("..", "..", "mods", "dino-multiverse", "fixture"))))
	defer site.Close()
	if err := b.Page.Call(ctx, "Page.navigate", map[string]string{"url": site.URL + "/dino.html"}, nil); err != nil {
		t.Fatal(err)
	}
	until := func(expr string) {
		t.Helper()
		for end := time.Now().Add(6 * time.Second); ; {
			v, err := b.Page.Eval(ctx, expr)
			if err == nil && string(v) == "true" {
				return
			}
			if time.Now().After(end) {
				t.Fatal("page timeout", expr, string(v), err)
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	until("Boolean(window.sunskipper)")
	req := loadRequest(t, b, "dino-multiverse")
	req.Locked = true
	if _, err := c.h.run(ctx, "apply", raw(req)); err != nil {
		t.Fatal(err)
	}
	hwnd, _, writer := winfixture.Editor(t)
	nodes, err := writer.Query(ctx, graph.Selector{CSS: "edit"})
	if err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	r := Request{PID: uint32(os.Getpid()), HWND: hwnd, Action: "values", Node: "uia/unknown", Tab: b.Session.TabID}
	c.reject("uia.commands", r)
	r.Node = "uia/" + nodes[0].ID
	c.call("uia.commands", r)
	c.reject("uia.commands", r)
	c.call("trace.start", Request{})
	for _, cmd := range []string{"night", "bird"} {
		if _, err := writer.Invoke(ctx, graph.Action{Node: nodes[0].ID, Name: "set-value", Args: raw("private line\r\n" + cmd)}); err != nil {
			t.Fatal(err)
		}
		until(fmt.Sprintf(`document.querySelector("[data-voodoo-mod=dino-multiverse]")?.dataset.command===%q`, cmd))
	}
	traceData := raw(c.call("trace.stop", Request{}))
	if bytes.Contains(traceData, []byte("private line")) || !bytes.Contains(traceData, []byte("runner.command")) {
		t.Fatal("incorrect command disclosure")
	}
	c.call("undo.mod", Request{Name: req.Record.ModID})
	c.call("undo.target", Request{})
	until(`!document.querySelector("[data-voodoo-mod=dino-multiverse]")`)
}
