package e2e

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/target"
	"voodoo/internal/testdata/winfixture"
)

func powershellBin() string {
	if path, err := exec.LookPath("pwsh"); err == nil {
		return path
	}
	if path, err := exec.LookPath("powershell.exe"); err == nil {
		return path
	}
	return "powershell"
}

func (h *live) demo(name string, flags ...string) []byte {
	h.t.Helper()
	args := []string{"-NoLogo", "-NoProfile", "-STA", "-NonInteractive", "-File", "../../scripts/demos/demo-" + name + ".ps1", "-Voodoo", h.exe}
	out, err := exec.CommandContext(h.ctx, powershellBin(), append(args, flags...)...).CombinedOutput()
	if err != nil {
		h.t.Fatalf("demo-%s: %v %s", name, err, out)
	}
	return out
}

func (h *live) launchedPage() {
	h.t.Helper()
	sess := target.LoadSessions()["chrome:isolated"]
	page, err := cdp.OpenPage(h.ctx, sess, sess.TabID)
	if err != nil {
		h.t.Fatal(err)
	}
	h.page = page
	h.tab = page.Target.ID
}

func (h *live) shot(p *cdp.Page, name string) {
	h.t.Helper()
	dir := os.Getenv("VOODOO_SCREENSHOTS")
	if dir == "" {
		return
	}
	var out struct{ Data []byte }
	if err := p.Call(h.ctx, "Page.captureScreenshot", map[string]any{"format": "png", "captureBeyondViewport": false}, &out); err != nil || len(out.Data) < 1000 {
		h.t.Fatalf("screenshot: %d bytes %v", len(out.Data), err)
	}
	if err := os.WriteFile(filepath.Join(dir, name+".png"), out.Data, 0600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *live) portal() {
	var out struct {
		Docked        bool
		Registrations []int
		Nodes         int
		Topic         string
	}
	report := h.demo("window-portal", "-Seconds", "2", "-Verify")
	if json.Unmarshal(report, &out) != nil || !out.Docked || fmt.Sprint(out.Registrations) != "[0 1 0]" || out.Nodes == 0 || out.Topic != "portal.ready" {
		h.t.Fatalf("portal: %s", report)
	}
	h.t.Logf("DWM live crop, move/resize and native cleanup %s", bytes.TrimSpace(report))
}

func (h *live) coop() {
	h.t.Setenv("TEMP", h.dir)
	h.t.Setenv("TMP", h.dir)
	// Limit cleanup to a unique file in this run's private directory.
	defer func() {
		docs, _ := filepath.Glob(filepath.Join(h.dir, "Voodoo-*.txt"))
		if len(docs) != 1 {
			return
		}
		name := strings.TrimSuffix(filepath.Base(docs[0]), ".txt")
		ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
		defer cancel()
		closeDoc := `$p=@(Get-Process Notepad -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowTitle.Contains($env:TEST_DOC) }); if ($p.Count -eq 1) { if (!$p[0].CloseMainWindow() -or !$p[0].WaitForExit(8000)) {throw 'private window did not close'} }`
		c := exec.CommandContext(ctx, powershellBin(), "-NoProfile", "-NonInteractive", "-Command", closeDoc)
		c.Env = append(c.Environ(), "TEST_DOC="+name)
		if out, err := c.CombinedOutput(); err != nil {
			h.t.Errorf("close Notepad: %s %v", out, err)
		}
	}()
	output := h.demo("notepad-coop", "-Seconds", "3", "-AutoUndo", "-Json")
	var report struct {
		PID                int
		Path               string
		RemotePeers, Edits int
		Overlay            uintptr
	}
	if err := json.Unmarshal(output, &report); err != nil || report.Edits < 1 || report.RemotePeers < 1 || report.Overlay == 0 || !strings.EqualFold(filepath.Dir(report.Path), h.dir) {
		h.t.Fatalf("room: %s %v", output, err)
	}
	initial, err := os.ReadFile(report.Path)
	if err != nil {
		h.t.Fatal(err)
	}
	var nodes []graph.Node
	if err := json.Unmarshal(h.cli("uia", "tree", "--pid", strconv.Itoa(report.PID), "--values", "--depth", "12", "--limit", "512"), &nodes); err != nil {
		h.t.Fatal(err)
	}
	restored := false
	for _, n := range nodes {
		if n.Role != "document" && n.Role != "edit" {
			continue
		}
		for _, c := range n.Cells {
			var text string
			if c.Name == "value" && json.Unmarshal(c.Value, &text) == nil && strings.ReplaceAll(string(initial), "\r\n", "\r") == strings.ReplaceAll(text, "\r\n", "\r") {
				restored = true
			}
		}
	}
	if !restored || !bytes.Contains(h.cli("relay", "status"), []byte("false")) {
		h.t.Fatal("co-op did not restore the editor and close the room")
	}
	h.t.Logf("one real Notepad editor, %d remote peers, %d acknowledged edits, original text and closed room verified", report.RemotePeers, report.Edits)
}

func (h *live) runner() {
	h.demo("dino", "-NoNotepad")
	h.launchedPage()
	p := h.page
	const hud = `document.querySelector("[data-voodoo-mod=dino-multiverse]")`
	h.wait(p, `window.sunskipper?.snapshot().phase==="ready" && !!`+hud)
	h.shot(p, "runner-ready")
	host, _, writer := winfixture.Editor(h.t)
	nodes, err := writer.Query(h.ctx, graph.Selector{CSS: "edit"})
	if err != nil || len(nodes) != 1 {
		h.t.Fatalf("command field: %d %v", len(nodes), err)
	}
	node := nodes[0].ID
	h.app("uia", "query", "--commands", "uia/"+string(node), "--pid", strconv.Itoa(os.Getpid()), "--hwnd", strconv.FormatUint(uint64(host), 10), "--values")
	send := func(command string) {
		h.t.Helper()
		text, _ := json.Marshal("private text\r\n" + command)
		if _, err := writer.Invoke(h.ctx, graph.Action{Node: node, Name: "set-value", Args: text}); err != nil {
			h.t.Fatal(err)
		}
		h.wait(p, hud+`.dataset.command===`+strconv.Quote(command))
	}
	h.check(p, `(sunskipper.start(),true)`)
	h.wait(p, `sunskipper.snapshot().phase==="crashed"`)
	h.shot(p, "runner-crash")
	h.check(p, `(window.crashTick=sunskipper.snapshot().tick,Number(`+hud+`.dataset.seconds)>=2.9)`)
	send("rewind")
	h.wait(p, hud+`.dataset.phase==="rewinding"`)
	h.wait(p, `sunskipper.snapshot().phase==="running" && `+hud+`.dataset.phase==="running"`)
	h.check(p, `crashTick-sunskipper.snapshot().tick>305 && crashTick-sunskipper.snapshot().tick<415`)
	send("night")
	h.wait(p, `sunskipper.snapshot().night`)
	h.shot(p, "runner-night")
	send("gravity 0.4")
	send("bird")
	send("speed 3x")
	h.check(p, `sunskipper.snapshot().speed===3 && sunskipper.snapshot().gravity===0.4`)
	h.app("branch", "checkpoint")
	h.app("branch", "fork", "accelerated")
	send("speed 1x")
	h.wait(p, `sunskipper.snapshot().speed===1`)
	h.app("branch", "checkout", "main")
	h.wait(p, `sunskipper.snapshot().speed===3`)
	h.app("branch", "rewind")
	h.cli("undo", "--mod", "dino-multiverse", "--app", "chrome", "--isolated")
	h.wait(p, `!window.__voodoo && !window.__voodooRun && !`+hud+` && sunskipper.snapshot().speed===1`)
	h.t.Log("controlled Win32 UIA editor → bus → original Canvas runner: all five commands, 3s trajectory rewind, real branch checkout/rewind, teardown")
}

func (h *live) runnerNotepad() {
	ps := func(code string) string {
		h.t.Helper()
		out, err := exec.CommandContext(h.ctx, powershellBin(), "-NoProfile", "-NonInteractive", "-Command", code).CombinedOutput()
		if err != nil {
			h.t.Fatalf("Notepad lifecycle: %v %s", err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if ps("if (Get-Process Notepad -ErrorAction SilentlyContinue) { 'busy' }") != "" {
		h.t.Fatal("Notepad is already open, refusing to use an existing window")
	}
	name := "voodoo-dino-" + rand.Text()
	docPath := filepath.Join(h.dir, name+".txt")
	if err := os.WriteFile(docPath, []byte("bridge"), 0600); err != nil {
		h.t.Fatal(err)
	}
	cmd := exec.CommandContext(h.ctx, "notepad.exe", docPath)
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	owned := fmt.Sprintf("Get-Process Notepad -ErrorAction SilentlyContinue | Where-Object { $_.MainWindowTitle.Contains('%s') }", name)
	defer func() {
		ps("$p=@(" + owned + "); if ($p.Count -eq 1) { if (!$p[0].CloseMainWindow() -or !$p[0].WaitForExit(8000)) { throw 'window did not close' } }")
		if err := cmd.Wait(); err != nil {
			h.t.Error(err)
		}
	}()
	pid := ps("for ($i=0; $i -lt 100; $i++) { $p=@(" + owned + "); if ($p.Count -eq 1) { $p[0].Id; break }; Start-Sleep -Milliseconds 100 }")
	if n, err := strconv.Atoi(pid); err != nil || n <= 0 {
		h.t.Fatal("no owned Notepad window")
	}
	var nodes []graph.Node
	if err := json.Unmarshal(h.cli("uia", "tree", "--pid", pid, "--depth", "12", "--limit", "512", "--values"), &nodes); err != nil {
		h.t.Fatal(err)
	}
	var nodeID graph.NodeID
	for _, n := range nodes {
		if n.Role != "document" && n.Role != "edit" {
			continue
		}
		for _, c := range n.Cells {
			var text string
			if c.Name == "value" && json.Unmarshal(c.Value, &text) == nil && strings.TrimSpace(text) == "bridge" {
				nodeID = n.ID
			}
		}
	}
	if nodeID == "" {
		h.t.Fatalf("Notepad editor node not found among %d nodes", len(nodes))
	}
	h.demo("dino", "-NoNotepad")
	h.launchedPage()
	p := h.page
	const hud = `document.querySelector("[data-voodoo-mod=dino-multiverse]")`
	h.wait(p, `window.sunskipper?.snapshot().phase==="ready" && !!`+hud)
	h.app("uia", "query", "--pid", pid, "--values", "--commands", string(nodeID))
	h.check(p, `(sunskipper.start(),true)`)
	h.wait(p, `Number(`+hud+`.dataset.seconds)>=2.9`)
	h.cli("uia", "set-value", string(nodeID), "--pid", pid, "--value", "night")
	h.wait(p, `sunskipper.snapshot().night`)
	h.cli("uia", "set-value", string(nodeID), "--pid", pid, "--value", "speed 2x")
	h.wait(p, `sunskipper.snapshot().speed===2`)
	h.cli("uia", "set-value", string(nodeID), "--pid", pid, "--value", "rewind")
	h.wait(p, hud+`.dataset.phase==="rewinding"`)
	h.wait(p, `sunskipper.snapshot().phase==="running" && `+hud+`.dataset.phase==="running"`)
	h.cli("undo")
	h.wait(p, `!window.__voodoo && !window.__voodooRun && !`+hud+` && sunskipper.snapshot().speed===1`)
	var restored []graph.Node
	if err := json.Unmarshal(h.cli("uia", "tree", "--pid", pid, "--depth", "12", "--limit", "512", "--values"), &restored); err != nil {
		h.t.Fatal(err)
	}
	ok := false
	for _, n := range restored {
		if n.ID == nodeID {
			for _, c := range n.Cells {
				var text string
				if c.Name == "value" && json.Unmarshal(c.Value, &text) == nil && strings.TrimSpace(text) == "bridge" {
					ok = true
				}
			}
		}
	}
	if !ok {
		h.t.Fatal("Notepad command document did not roll back to initial text")
	}
	h.t.Log("real spawned notepad.exe -> UIA commands -> Dino 3s rewind -> global undo verified")
}

func (h *live) nativeRunner() {
	h.demo("dino", "-NoNotepad", "-ChromeDino")
	h.launchedPage()
	h.wait(h.page, `!!window.__voodooRun?.hero`)
	h.app("ghost", "key", "Space")
	h.wait(h.page, `window.__voodooRun.phase==="running"`)
	h.wait(h.page, `Number(document.querySelector("[data-voodoo-mod=dino-multiverse]").dataset.seconds)>2.9`)
	h.app("ghost", "key", "r")
	h.wait(h.page, `document.querySelector("[data-voodoo-mod=dino-multiverse]").dataset.phase==="rewinding"`)
	h.wait(h.page, `document.querySelector("[data-voodoo-mod=dino-multiverse]").dataset.phase==="running"`)
	h.cli("undo", "--mod", "dino-multiverse", "--app", "chrome", "--isolated")
	h.wait(h.page, `!window.__voodooDinoHost && !window.__voodooRun && !window.__voodoo`)
	h.t.Log("installed Chrome Dino adapter, live state rewind, and clean removal")
}

func (h *live) shaderHero() { h.shaderLab("webgl") }
func (h *live) canvasHero() { h.shaderLab("2d", "-Canvas2D") }

func (h *live) shaderLab(kind string, flags ...string) {
	h.demo("shader-xray", flags...)
	h.launchedPage()
	p := h.page
	const bar = `document.querySelector("[data-voodoo-mod=canvas-xray-shader]")`
	h.wait(p, `window.spectral?.frame>2 && Number(`+bar+`?.dataset.draws)>0`)
	h.check(p, `spectral.renderer===`+strconv.Quote(kind))
	h.shot(p, "shader-"+kind)
	for _, mode := range []string{"xray", "crt", "wireframe", "original"} {
		h.check(p, fmt.Sprintf(`(document.querySelector("[data-pass=%s]").click(),true)`, mode))
		h.wait(p, bar+".dataset.mode==="+strconv.Quote(mode))
		if mode == "xray" {
			h.shot(p, "shader-"+kind+"-xray")
		}
	}
	if kind == "webgl" {
		s := h.startStudio()
		ui := h.open(s.URL)
		defer ui.Close()
		token, _ := json.Marshal(s.Token)
		h.wait(ui, `!!document.querySelector("#login") && document.readyState==="complete"`)
		h.check(ui, `(document.querySelector("#token").value=`+string(token)+`,document.querySelector("#login").requestSubmit(),true)`)
		h.wait(ui, `document.querySelector("#status").textContent==="Live"`)
		h.check(ui, `(document.querySelector("[data-panel=shader]").click(),document.querySelector("#shader-inspect").click(),true)`)
		h.wait(ui, `!!document.querySelector('input[aria-label="uHue"]')`)
		h.shot(ui, "shader-studio")
		h.check(ui, `(()=>{const el=document.querySelector('input[aria-label="uHue"]');el.value="0.4";el.dispatchEvent(new Event("input"));return true})()`)
		h.wait(p, `Math.abs(spectral.uniform("uHue")-.4)<.001`)
		h.check(ui, `(document.querySelector("#shader-undo").click(),true)`)
		h.wait(p, `Math.abs(spectral.uniform("uHue"))<.001`)
	}
	h.cli("undo", "--mod", "canvas-xray-shader", "--app", "chrome", "--isolated")
	h.wait(p, `!window.__voodoo && !`+bar+` && !document.querySelector("#spectral").style.filter`)
	h.cli("undo", "chrome", "--isolated")
	h.check(p, `!globalThis[Symbol.for("voodoo.shader.v1")]`)
	h.t.Logf("%s: live draws, four HUD states, no residual filter or instrumentor", kind)
}

func (h *live) site() {
	srv := httptest.NewServer(http.FileServer(http.Dir("../../docs")))
	h.t.Cleanup(srv.Close)
	h.page = h.open(srv.URL + "/")
	p := h.page
	h.wait(p, `document.readyState==="complete" && !!document.querySelector("#drivers-tab")`)
	for _, view := range []struct {
		w, h int
		name string
	}{{1440, 960, "desktop"}, {390, 844, "mobile"}} {
		if err := p.Call(h.ctx, "Emulation.setDeviceMetricsOverride", map[string]any{"width": view.w, "height": view.h, "deviceScaleFactor": 1, "mobile": view.w < 500}, nil); err != nil {
			h.t.Fatal(err)
		}
		h.wait(p, fmt.Sprintf(`innerWidth===%d && document.documentElement.scrollWidth<=innerWidth`, view.w))
		h.shot(p, "site-"+view.name)
	}
	h.check(p, `(document.querySelector("#drivers-tab").click(),document.querySelector("#layer-info").textContent.includes("VDP"))`)
	h.check(p, `(document.querySelector("#mcp-tab").click(),document.querySelector("#snippet").textContent.includes("mcpServers"))`)
	h.check(p, `(document.querySelector("#budget").value="40",document.querySelector("#budget").dispatchEvent(new Event("input")),document.querySelector("#result").textContent.includes("Blocked"))`)
	var manifest string
	data, err := p.Eval(h.ctx, `document.querySelector("#manifest").textContent`)
	if err != nil || json.Unmarshal(data, &manifest) != nil || !strings.Contains(manifest, ">= 40") {
		h.t.Fatal("interactive manifest")
	}
	if _, err := modpkg.ParseManifest([]byte(manifest)); err != nil {
		h.t.Fatal(err)
	}
	if pending, err := journal.Default().Pending(h.ctx); err != nil || len(pending) != 0 {
		h.t.Fatalf("unexpected site receipts: %d %v", len(pending), err)
	}
	h.t.Log("desktop/mobile widths, architecture explorer, MCP tab and interactive manifest verified")
}
