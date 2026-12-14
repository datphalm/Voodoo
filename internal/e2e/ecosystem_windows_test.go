package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/studio"
	"voodoo/internal/vdp"
)

type studioSession struct{ URL, Token string }

func (h *live) startStudio() studioSession {
	h.t.Helper()
	var s studioSession
	if json.Unmarshal(h.cli("studio", "start"), &s) != nil || s.Token == "" || !strings.HasPrefix(s.URL, "http://127.0.0.1:") {
		h.t.Fatal("missing Studio credentials")
	}
	return s
}

func (h *live) studioRequest(s studioSession, path string, body any, success bool) []byte {
	h.t.Helper()
	method := "GET"
	var payload []byte
	if body != nil {
		method = "POST"
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			h.t.Fatal(err)
		}
	}
	req, err := http.NewRequestWithContext(h.ctx, method, s.URL+"/api/"+path, bytes.NewReader(payload))
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set("Origin", s.URL)
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, 16<<20))
	if err != nil || (res.StatusCode >= 200 && res.StatusCode < 300) != success {
		h.t.Fatalf("Studio %s: %d %s, %v", path, res.StatusCode, data, err)
	}
	return data
}

func (h *live) authorizedUIA(pid string, node graph.NodeID) {
	s := h.startStudio()
	bp := studio.Blueprint{ID: "native-test", Target: "local", Nodes: []studio.Block{
		{ID: "go", Kind: "trigger", Op: "apply"},
		{ID: "write", Kind: "action", Op: "uia.action", Args: json.RawMessage(fmt.Sprintf(`{"action":"set-value","node":%q,"value":"UIA Studio edit"}`, node))},
		{ID: "notice", Kind: "action", Op: "layer", Args: json.RawMessage(`{"text":"UI Automation • reversible preview","width":360,"height":55}`)},
	}, Edges: []studio.Edge{{From: "go", To: "write"}, {From: "go", To: "notice"}}}
	h.studioRequest(s, "blueprint/compile?target=local", bp, true)
	h.studioRequest(s, "blueprint/apply?target=local", bp, false)
	h.cli("uia", "query", "--pid", pid, "--allow-mod", "native-test", "--depth", "12", "--limit", "512", "--values")
	h.studioRequest(s, "blueprint/apply?target=local", bp, true)
	if !bytes.Contains(h.cli("uia", "tree", "--pid", pid, "--depth", "12", "--limit", "512", "--values"), []byte("UIA Studio edit")) {
		h.t.Fatal("authorized blueprint did not reach Notepad")
	}
	h.studioRequest(s, "undo", map[string]string{"target": "local", "name": "native-test"}, true)
	h.t.Log("UIA blueprint denied without grant, then applied to the authorized document with a tracked native layer and rolled back")
}

func (h *live) inventoryADB() string {
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		h.t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			conn, err := l.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(3 * time.Second))
			var query [16]byte
			if _, err := io.ReadFull(conn, query[:]); err == nil && string(query[:]) == "000chost:devices" {
				const devices = "emulator-5554\tdevice\n"
				fmt.Fprintf(conn, "OKAY%04x%s", len(devices), devices)
			} else {
				h.t.Error("unexpected request to device-list-only ADB fixture")
			}
			conn.Close()
		}
	}()
	h.t.Cleanup(func() { l.Close(); <-done })
	return l.Addr().String()
}

func (h *live) ecosystem() {
	sample := filepath.Join(h.dir, "signal.txt")
	if err := os.WriteFile(sample, []byte("original"), 0600); err != nil {
		h.t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		args []string
	}{
		{"android", []string{"--adb", h.inventoryADB()}},
		{"audio", nil},
		{"fsclip", []string{"--path", sample, "--write"}},
		{"sysmon", []string{"--interval", "200ms"}},
	} {
		exe := filepath.Join(filepath.Dir(h.exe), "voodoo-driver-"+test.name+".exe")
		if out, err := exec.CommandContext(h.ctx, "go", "build", "-o", exe, "../../cmd/voodoo-driver-"+test.name).CombinedOutput(); err != nil {
			h.t.Fatal(err, string(out))
		}
		cmd := []string{"vdp", "connect", "--command", exe, "--"}
		var hello vdp.Welcome
		if err := json.Unmarshal(h.cli(append(cmd, test.args...)...), &hello); err != nil || hello.Driver != test.name || hello.Version != 1 {
			h.t.Fatalf("welcome: %v %v", hello, err)
		}
	}
	var peers []vdp.Welcome
	if err := json.Unmarshal(h.cli("vdp", "list"), &peers); err != nil || len(peers) != 4 {
		h.t.Fatal(peers, err)
	}
	s := h.startStudio()
	var nodes []graph.Node
	if err := json.Unmarshal(h.studioRequest(s, "graph?target=local", nil, true), &nodes); err != nil {
		h.t.Fatal(err)
	}
	counts := map[string]int{}
	for _, n := range nodes {
		if n.Kind != graph.VDP {
			h.t.Fatal("unexpected provider kind")
		}
		counts[n.Provider]++
	}
	if counts["android"] != 1 || counts["fsclip"] != 1 || counts["sysmon"] != 2 {
		h.t.Fatalf("missing graph nodes: %v", counts)
	}
	h.t.Logf("four authenticated standalone drivers, Studio graph node counts: %v", counts)
	if !bytes.Contains(h.cli("graph", "read", "sysmon/process", "pid"), []byte("value")) {
		h.t.Fatal("process read failed")
	}
	if !bytes.Contains(h.cli("graph", "read", "sysmon/tcp", "connections"), []byte("value")) {
		h.t.Fatal("connection count failed")
	}
	h.cli("trace", "start")
	if err := os.WriteFile(sample, []byte("external edit"), 0600); err != nil {
		h.t.Fatal(err)
	}
	for until := time.Now().Add(5 * time.Second); ; {
		if bytes.Contains(h.cli("trace", "snapshot"), []byte("fsclip/")) {
			break
		}
		if time.Now().After(until) {
			h.t.Fatal("file event never reached trace")
		}
		time.Sleep(80 * time.Millisecond)
	}
	h.cli("graph", "write", "fsclip/file/signal.txt", "text", "--value", `"pending"`)
	if got, err := os.ReadFile(sample); err != nil || string(got) != "pending" {
		h.t.Fatal("file write", err)
	}
	h.crash()
	h.cli("undo", "--recover")
	h.cli("undo", "--recover")
	if got, err := os.ReadFile(sample); err != nil || string(got) != "external edit" {
		h.t.Fatalf("failed crash rollback: %q %v", got, err)
	}
	if claims, err := journal.Default().Pending(h.ctx); err != nil || len(claims) != 0 {
		h.t.Fatalf("remaining receipts: %d, %v", len(claims), err)
	}
	h.t.Log("real filesystem change reached trace, graph write rolled back after forced Sidecar death, repeated recovery left no owned drivers or receipts")
}

func (h *live) studioLabs() {
	h.fixture()
	h.app("graph", "query", "#save")
	s := h.startStudio()
	p := h.open(s.URL)
	defer p.Close()
	token, _ := json.Marshal(s.Token)
	h.wait(p, `!!document.querySelector("#login") && document.readyState==="complete"`)
	h.check(p, `(document.querySelector("#token").value=`+string(token)+`,document.querySelector("#login").requestSubmit(),true)`)
	h.wait(p, `document.querySelector("#status").textContent==="Live" && document.querySelector("#scope").value==="chrome:isolated"`)
	click := func(selector string) {
		h.t.Helper()
		h.check(p, fmt.Sprintf(`(document.querySelector(%q).click(),true)`, selector))
	}
	click("[data-panel=blueprint]")
	h.wait(p, `!document.querySelector("#bp-apply").disabled && document.querySelector("#bp-manifest").textContent.includes("studio.pulse")`)
	out, err := p.Eval(h.ctx, `document.querySelector("#bp-manifest").textContent`)
	var manifest string
	if err != nil || json.Unmarshal(out, &manifest) != nil {
		h.t.Fatal(err)
	}
	if _, err := modpkg.ParseManifest([]byte(manifest)); err != nil {
		h.t.Fatal(err)
	}
	click("#bp-apply")
	click("#accept")
	h.wait(p, `document.querySelector("#feedback").textContent.includes("Installed studio-signal")`)
	click("[data-panel=trace]")
	click("#trace-start")
	h.wait(p, `document.querySelector("#trace-state").textContent==="Recording"`)
	h.wait(p, `document.querySelector("#trace-events").textContent.includes("studio.pulse") && !document.querySelector("#trace-wish").disabled`)
	click("#trace-stop")
	h.wait(p, `document.querySelector("#trace-state").textContent==="Stopped"`)
	click("#trace-wish")
	h.wait(p, `document.querySelector("#trace-manifest").textContent.includes("[mod]")`)
	h.studioRequest(s, "undo", map[string]string{"target": "chrome:isolated", "name": "studio-signal"}, true)
	folder := filepath.Join(h.dir, "studio-signal")
	if err := os.Mkdir(folder, 0700); err != nil {
		h.t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(folder, "mod.toml"), []byte(manifest), 0600); err != nil {
		h.t.Fatal(err)
	}
	h.cli("apply", folder, "chrome", "--tab", h.tab, "--isolated")
	h.cli("undo", "studio-signal", "--app", "chrome", "--isolated")
	h.check(h.page, `(()=>{ window.board=document.body.appendChild(document.createElement('canvas'));window.brush=board.getContext('2d');brush.fillRect(0,0,30,30);return true })()`)
	click("[data-panel=shader]")
	click("#shader-inspect")
	h.wait(p, `!!document.querySelector("#shader-canvas").value && !document.querySelector("[data-pass=xray]").disabled`)
	click("[data-pass=xray]")
	h.wait(h.page, `!!board.style.filter`)
	h.wait(p, `document.querySelector("[data-pass=xray]").getAttribute("aria-pressed")==="true"`)
	click("[data-pass=xray]")
	h.wait(h.page, `!board.style.filter`)
	h.t.Log("Studio v2 graph preview, authenticated live apply, trace to Wish, exported manifest CLI apply and undo, Shader Lab X-Ray toggle and restoration")
}
