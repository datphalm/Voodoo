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
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
	"voodoo/internal/testdata/winfixture"
)

type live struct {
	t             *testing.T
	ctx           context.Context
	exe, dir, tab string
	page          *cdp.Page
	driver        *exec.Cmd
}

type e2eRes struct {
	gdi, user  uint32
	handles    uint32
	goroutines int
}

func sampleE2ERes(t *testing.T) e2eRes {
	t.Helper()
	http.DefaultClient.CloseIdleConnections()
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	var handles uint32
	if ok, _, err := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessHandleCount").Call(uintptr(h), uintptr(unsafe.Pointer(&handles))); ok == 0 {
		t.Fatal(err)
	}
	gui := syscall.NewLazyDLL("user32.dll").NewProc("GetGuiResources")
	gdi, _, _ := gui.Call(uintptr(h), 0)
	user, _, _ := gui.Call(uintptr(h), 1)
	return e2eRes{gdi: uint32(gdi), user: uint32(user), handles: handles, goroutines: runtime.NumGoroutine()}
}

func TestLiveRuntime(t *testing.T) {
	if os.Getenv("VOODOO_LIVE_TEST") != "1" {
		t.Skip("set VOODOO_LIVE_TEST=1 to use installed Chrome and Notepad")
	}
	resCold := sampleE2ERes(t)
	bin := t.TempDir()
	for exe, pkg := range map[string]string{"voodoo.exe": "../../cmd/voodoo", "driver.exe": "../vdp/testdata/driver"} {
		if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", filepath.Join(bin, exe), pkg).CombinedOutput(); err != nil {
			t.Fatalf("build: %v %s", err, out)
		}
	}
	if !t.Run("Warmup", func(t *testing.T) {
		wdir := t.TempDir()
		t.Setenv("LOCALAPPDATA", wdir)
		t.Setenv("APPDATA", wdir)
		host, _, writer := winfixture.Editor(t)
		nodes, err := writer.Query(t.Context(), graph.Selector{CSS: "edit"})
		if err != nil || len(nodes) != 1 {
			t.Fatalf("warmup query: %d %v", len(nodes), err)
		}
		if _, err := writer.Invoke(t.Context(), graph.Action{Node: nodes[0].ID, Name: "set-value", Args: json.RawMessage(`"warm"`)}); err != nil {
			t.Fatalf("warmup invoke: %v", err)
		}
		if out, err := exec.CommandContext(t.Context(), filepath.Join(bin, "voodoo.exe"), "uia", "tree", "--json", "--pid", strconv.Itoa(os.Getpid()), "--hwnd", strconv.FormatUint(uint64(host), 10), "--values").CombinedOutput(); err != nil {
			t.Fatalf("warmup uia: %v %s", err, out)
		}
		stopCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if out, err := exec.CommandContext(stopCtx, filepath.Join(bin, "voodoo.exe"), "sidecar", "stop", "--json").CombinedOutput(); err != nil {
			t.Fatalf("warmup sidecar stop: %v %s", err, out)
		}
		srv := httptest.NewServer(http.NotFoundHandler())
		defer srv.Close()
		if r, err := http.Get(srv.URL); err == nil {
			r.Body.Close()
		}
	}) {
		return
	}
	resWarm := sampleE2ERes(t)
	var resBase e2eRes
	for _, test := range []struct {
		name string
		run  func(*live)
	}{
		{"Notepad", (*live).notepad},
		{"Graft", (*live).graft},
		{"Showcases", (*live).showcases},
		{"Chrome", (*live).chrome},
		{"Core", (*live).core},
		{"Ecosystem", (*live).ecosystem},
		{"StudioLabs", (*live).studioLabs},
		{"Runner", (*live).runner},
		{"RunnerNotepad", (*live).runnerNotepad},
		{"ChromeDino", (*live).nativeRunner},
		{"ShaderHero", (*live).shaderHero},
		{"Canvas2D", (*live).canvasHero},
		{"Portal", (*live).portal},
		{"Coop", (*live).coop},
		{"ToolsAndTop", (*live).toolsAndTop},
		{"Site", (*live).site},
	} {
		if !t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("LOCALAPPDATA", dir)
			t.Setenv("APPDATA", dir)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
			defer cancel()
			h := &live{t: t, ctx: ctx, exe: filepath.Join(bin, "voodoo.exe"), dir: dir}
			defer h.cleanup()
			test.run(h)
		}) {
			return
		}
		cur := sampleE2ERes(t)
		if test.name == "Notepad" {
			resBase = cur
		}
		t.Logf("res after %s: %+v", test.name, cur)
	}
	resAfter := sampleE2ERes(t)
	t.Logf("LIVE E2E RESOURCE HYGIENE: cold %+v -> warm %+v -> base %+v -> after %+v", resCold, resWarm, resBase, resAfter)
	if resAfter.gdi > resBase.gdi || resAfter.user > resBase.user+6 || resAfter.goroutines > resBase.goroutines+2 || resAfter.handles > resBase.handles+48 {
		t.Errorf("live E2E resource leak: cold %+v -> warm %+v -> base %+v -> after %+v", resCold, resWarm, resBase, resAfter)
	}
}

func (h *live) toolsAndTop() {
	h.cli("sidecar", "start")
	h.cli("top", "--once")
	out, err := exec.CommandContext(h.ctx, h.exe, "top", "--once").CombinedOutput()
	if err != nil || !bytes.Contains(out, []byte("VOODOO   /   TOP")) || !bytes.Contains(out, []byte("TARGETS / VDP")) {
		h.t.Fatalf("top --once: %v %s", err, out)
	}
	pkgDir := filepath.Join(h.dir, "e2e-pkg")
	archive := filepath.Join(h.dir, "e2e-pkg.tar.gz")
	pulled := filepath.Join(h.dir, "e2e-pulled")
	h.cli("init", pkgDir, "--id", "e2e-pkg")
	h.cli("verify", pkgDir)
	h.cli("pack", pkgDir, "--out", archive)
	h.cli("verify", archive)
	h.cli("pull", archive, pulled)
	h.cli("verify", pulled)
	h.cli("undo", "--recover")
	if _, err := os.Stat(pulled); !os.IsNotExist(err) {
		h.t.Fatalf("pulled package survived undo --recover: %v", err)
	}
	h.t.Log("voodoo top --once and init -> verify -> pack -> verify -> pull -> undo --recover verified")
}

func (h *live) cli(args ...string) []byte {
	h.t.Helper()
	out, err := exec.CommandContext(h.ctx, h.exe, append([]string{args[0], "--json"}, args[1:]...)...).CombinedOutput()
	if err != nil || !json.Valid(out) {
		h.t.Fatalf("%s: %v %s", args[0], err, out)
	}
	return out
}

func (h *live) app(args ...string) []byte {
	h.t.Helper()
	return h.cli(append(args, "--app", "chrome", "--isolated", "--tab", h.tab)...)
}

func (h *live) script(path string, args ...string) {
	h.t.Helper()
	cmd := exec.CommandContext(h.ctx, powershellBin(), append([]string{"-NoProfile", "-NonInteractive", "-File", "../../mods/" + path + ".ps1", "-Voodoo", h.exe}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("%s: %v %s", path, err, out)
	}
	h.t.Logf("%s: %s", path, bytes.TrimSpace(out))
}

func (h *live) cleanup() {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if out, err := exec.CommandContext(ctx, h.exe, "undo", "--json").CombinedOutput(); err != nil {
		h.t.Errorf("undo: %v %s", err, out)
	}
	if sc, _ := sidecar.Active(ctx); sc != nil {
		h.t.Error("Sidecar survived undo")
		_, _ = sidecar.Stop(ctx)
	}
	if h.driver != nil {
		timer := time.AfterFunc(6*time.Second, func() { _ = h.driver.Process.Kill() })
		if err := h.driver.Wait(); err != nil {
			h.t.Errorf("VDP rollback: %v", err)
		}
		timer.Stop()
		if !h.t.Failed() {
			if result, err := h.page.Eval(ctx, restored); err != nil || string(result) != "true" {
				h.t.Errorf("global undo left state or a graph observer: %s %v", result, err)
			}
		}
	}
	if h.page != nil {
		if err := h.page.Close(); err != nil {
			h.t.Error(err)
		}
	}
	if len(target.LoadAppliedMods()) != 0 {
		h.t.Error("stale mod records")
	}
	s, ok := target.LoadSessions()["chrome:isolated"]
	if !ok {
		return
	}
	if s.KeeperPID != 0 {
		h.t.Error("stale keeper")
	}
	if !s.Isolated || !strings.EqualFold(s.UserDataDir, cdp.ProfileDir("chrome")) || cdp.ListenerPID(s.Port) != s.PID ||
		!strings.EqualFold(cdp.FlagValue(cdp.CommandLine(s.PID), "--user-data-dir="), s.UserDataDir) {
		h.t.Error("refusing to close an unverified browser")
		return
	}
	c, err := cdp.DialCDP(ctx, s.BrowserWSURL)
	if err != nil {
		h.t.Error(err)
		return
	}
	_ = c.Call(ctx, "", "Browser.close", nil, nil)
	c.Close()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); {
		if cdp.ListenerPID(s.Port) != s.PID && cdp.CommandLine(s.PID) == "" {
			return
		}
		time.Sleep(75 * time.Millisecond)
	}
	h.t.Error("isolated Chrome did not exit")
}

func (h *live) notepad() {
	name := "voodoo-" + rand.Text()
	path := filepath.Join(h.dir, name+".txt")
	if err := os.WriteFile(path, []byte("UI Automation check"), 0600); err != nil {
		h.t.Fatal(err)
	}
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
	cmd := exec.CommandContext(h.ctx, "notepad.exe", path)
	if err := cmd.Start(); err != nil {
		h.t.Fatal(err)
	}
	// The System32 launcher can hand off to packaged Notepad with another PID.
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
	out := h.cli("uia", "tree", "--pid", pid, "--depth", "3", "--limit", "96")
	if json.Unmarshal(out, &nodes) != nil || len(nodes) < 2 || !strings.Contains(nodes[0].Name, name) {
		h.t.Fatalf("expected a native document window and controls, got %d nodes", len(nodes))
	}
	for _, n := range nodes {
		if n.Kind != graph.UIA || string(n.Attributes["pid"]) != pid {
			h.t.Fatal("UIA escaped the selected process")
		}
	}
	h.t.Logf("Notepad returned %d scoped nodes", len(nodes))
	read := func(want string) graph.NodeID {
		h.t.Helper()
		raw := h.cli("uia", "tree", "--pid", pid, "--depth", "12", "--limit", "512", "--values")
		var nodes []graph.Node
		if err := json.Unmarshal(raw, &nodes); err != nil {
			h.t.Fatal(err)
		}
		for _, n := range nodes {
			for _, c := range n.Cells {
				if c.Name == "value" {
					var text string
					if json.Unmarshal(c.Value, &text) == nil && strings.TrimSpace(text) == want {
						return n.ID
					}
				}
			}
		}
		for _, n := range nodes {
			if n.Role == "document" || n.Role == "edit" {
				h.t.Logf("control %s %s with %d cells", n.ID, n.Role, len(n.Cells))
			}
		}
		h.t.Fatalf("Notepad document value %q not found among %d nodes", want, len(nodes))
		return ""
	}
	node := read("UI Automation check")
	h.authorizedUIA(pid, node)
	read("UI Automation check")
	h.cli("uia", "set-value", string(node), "--pid", pid, "--value", "Restorable text Ω")
	read("Restorable text Ω")
	h.cli("undo")
	read("UI Automation check")
	h.cli("uia", "set-value", string(node), "--pid", pid, "--value", "Crash recovery check")
	read("Crash recovery check")
	h.crash()
	h.cli("undo", "--recover")
	read("UI Automation check")
	h.t.Log("scoped value write, normal rollback, abrupt Sidecar exit and WAL restore verified")
}

func (h *live) graft() {
	h.script("cross-app-graft/demo", "-Seconds", "0")
	if sc, _ := sidecar.Active(h.ctx); sc != nil {
		h.t.Fatal("graft demo left a Sidecar")
	}
}

func (h *live) open(url string) *cdp.Page {
	h.t.Helper()
	var result target.AttachResult
	// Occluded Windows tabs may lack a compositor frame for CDP hit testing.
	raw := h.cli("attach", "chrome", "--isolated", "--url", url, "--",
		"--disable-backgrounding-occluded-windows", "--disable-features=CalculateNativeWinOcclusion")
	if err := json.Unmarshal(raw, &result); err != nil || !result.Isolated || len(result.Targets) != 1 {
		h.t.Fatal("expected one isolated Chrome tab")
	}
	// Target.createTarget may return while the tab still has an empty URL.
	session := target.LoadSessions()["chrome:isolated"]
	var p *cdp.Page
	var err error
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); {
		p, err = cdp.OpenPage(h.ctx, session, result.Targets[0].ID)
		if err == nil {
			return p
		}
		if !strings.Contains(err.Error(), "matched 0 pages") {
			break
		}
		time.Sleep(75 * time.Millisecond)
	}
	h.t.Fatal(err)
	return nil
}

func (h *live) fixture() string {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>QA</title><main><input id="probe" style="position:fixed;left:0;top:0;width:150px;height:50px">
			<button id="save" aria-label="Save parcel">Save parcel</button></main>
			<script>window.label=()=>""; window.calc={quote:function quote(amount){return Math.round(amount*1.25)+7}}</script>`)
		case "/probe.wasm":
			w.Header().Set("Content-Type", "application/wasm")
			w.Write([]byte("\x00asm\x01\x00\x00\x00\x01\x05\x01\x60\x00\x01\x7f\x03\x02\x01\x00\x05\x03\x01\x00\x01\x06\x06\x01\x7f\x00\x41\x07\x0b\x07\x07\x01\x03get\x00\x00\x0a\x06\x01\x04\x00\x23\x00\x0b"))
		case "/sample.pb":
			w.Header().Set("Content-Type", "application/x-protobuf")
			w.Write([]byte{8, 21})
		case "/stack":
			fmt.Fprint(w, "$")
		default:
			http.NotFound(w, r)
		}
	}))
	h.t.Cleanup(srv.Close)
	h.page = h.open(srv.URL + "/")
	h.tab = h.page.Target.ID
	h.wait(h.page, `typeof label==="function" && document.readyState==="complete"`)
	return srv.URL
}

func (h *live) wait(page *cdp.Page, test string) {
	h.t.Helper()
	var out json.RawMessage
	var err error
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); {
		out, err = page.Eval(h.ctx, test)
		if err == nil && string(out) == "true" {
			return
		}
		time.Sleep(80 * time.Millisecond)
	}
	h.t.Fatalf("condition %s: %s %v", test, out, err)
}

func (h *live) check(page *cdp.Page, expr string) {
	h.t.Helper()
	if got, err := page.Eval(h.ctx, expr); err != nil || string(got) != "true" {
		h.t.Fatalf("page assertion: %s %v", got, err)
	}
}

func (h *live) showcases() {
	h.fixture()
	h.cli("apply", "../../mods/live-api-bridge", "chrome", "--isolated", "--tab", h.tab)
	h.script("live-api-bridge/check")
	h.cli("undo", "live-api-bridge", "--app", "chrome", "--isolated")
	h.check(h.page, `!document.getElementById("voodoo-bridge-status")`)
	if !bytes.Contains(h.app("expose", "status"), []byte(`"running": false`)) {
		h.t.Fatal("gateway survived undo")
	}
	h.script("multiverse-sandbox/demo", "-Tab", h.tab)
	h.check(h.page, noObserver)
	intent := filepath.Join(h.dir, "intent.json")
	bundle := filepath.Join(h.dir, "wish")
	spec := `{"id":"rename-save","target":"chrome","selector":"#save","action":"graph.write","name":"text","expect":"Save parcel","value":"Confirm"}`
	if err := os.WriteFile(intent, []byte(spec), 0600); err != nil {
		h.t.Fatal(err)
	}
	h.app("wish", "compile", intent, "--out", bundle)
	h.app("wish", "verify", bundle)
	h.check(h.page, `document.querySelector("#save").textContent==="Save parcel"`)
	h.cli("apply", bundle, "chrome", "--isolated", "--tab", h.tab, "--lock")
	h.check(h.page, `document.querySelector("#save").textContent==="Confirm"`)
	h.cli("undo", "rename-save", "--app", "chrome", "--isolated")
	h.check(h.page, `document.querySelector("#save").textContent==="Save parcel"`)
}
