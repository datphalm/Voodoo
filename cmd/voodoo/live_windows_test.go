package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

func TestLiveIsolated(t *testing.T) {
	if os.Getenv("VOODOO_LIVE_TEST") != "1" {
		t.Skip("set VOODOO_LIVE_TEST=1 to launch installed apps in temporary profiles")
	}
	root := t.TempDir()
	exe := filepath.Join(root, "voodoo.exe")
	if out, err := exec.Command("go", "build", "-o", exe, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("APPDATA", root)
	ctx, cancel := context.WithTimeout(t.Context(), 240*time.Second)
	defer cancel()
	cli := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, append(args, "--json")...)
		cmd.Dir = filepath.Join("..", "..")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", args, err, out)
		}
		return string(out)
	}
	rpc := func(name string, args map[string]any) string {
		t.Helper()
		msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "tools/call", "params": map[string]any{"name": name, "arguments": args}})
		cmd := exec.CommandContext(ctx, exe, "mcp")
		cmd.Stdin = bytes.NewReader(msg)
		cmd.Dir = filepath.Join("..", "..")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("MCP: %v", err)
		}
		var got struct {
			Result struct {
				IsError bool
				Content []struct{ Text string }
			}
		}
		if json.Unmarshal(out, &got) != nil || got.Result.IsError || len(got.Result.Content) == 0 {
			t.Fatalf("%s: %s", name, out)
		}
		return got.Result.Content[0].Text
	}
	closeTargets := func() {
		cleanup, stop := context.WithTimeout(context.Background(), 30*time.Second)
		defer stop()
		for _, s := range target.LoadSessions() {
			if !s.Isolated || !strings.EqualFold(s.UserDataDir, cdp.ProfileDir(s.AppID)) || cdp.ListenerPID(s.Port) != s.PID || !strings.EqualFold(cdp.FlagValue(cdp.CommandLine(s.PID), "--user-data-dir="), s.UserDataDir) {
				continue
			}
			_ = exec.Command(exe, "undo", s.AppID, "--isolated").Run()
			c, err := cdp.DialCDP(cleanup, s.BrowserWSURL)
			if err == nil {
				_ = c.Call(cleanup, "", "Browser.close", nil, nil)
				c.Close()
			}
			for limit := time.Now().Add(10 * time.Second); time.Now().Before(limit); {
				if cdp.ListenerPID(s.Port) != s.PID && cdp.CommandLine(s.PID) == "" {
					break
				}
				time.Sleep(50 * time.Millisecond)
			}
			if cdp.ListenerPID(s.Port) == s.PID || cdp.CommandLine(s.PID) != "" {
				t.Errorf("isolated %s did not exit", s.AppID)
			}
			if s.AppID == "discord" {
				ps, err := exec.LookPath("pwsh")
				if err != nil {
					ps = "powershell.exe"
				}
				out, err := exec.CommandContext(cleanup, ps, "-NoProfile", "-NonInteractive", "-Command", closeDiscordHandoff).CombinedOutput()
				if err != nil {
					t.Errorf("Discord handoff cleanup: %v %s", err, out)
				} else if len(out) != 0 {
					t.Logf("%s", bytes.TrimSpace(out))
				}
			}
		}
	}
	defer func() {
		closeTargets()
		_ = exec.Command(exe, "sidecar", "stop").Run()
	}()
	freePort := func() string {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		return strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	}
	sidecarPort := freePort()
	cli("sidecar", "start", "--port", sidecarPort)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html")
			fmt.Fprint(w, `<title>Local surgery</title><body><script src="/app.js"></script><script>window.ready=fetch('/api/fixture').then(r=>r.text())</script></body>`)
		case "/app.js":
			w.Header().Set("Content-Type", "text/javascript")
			w.Header().Set("Content-Encoding", "gzip")
			z := gzip.NewWriter(w)
			fmt.Fprint(z, "window.original=true;")
			z.Close()
		case "/api/fixture", "/api/time":
			hits.Add(1)
			fmt.Fprint(w, "origin")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	write := func(path, data string) {
		t.Helper()
		if err := target.AtomicWriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mod := filepath.Join(root, "fixture")
	write(filepath.Join(mod, "mod.js"), `await voodoo.state.save("test",42);
	  window.check=await voodoo.state.load("test");
	  window.relayDenied=await voodoo.net.relay(location.href).then(()=>false,()=>true);`)
	manifest := fmt.Sprintf(`[mod]
id="fixture"
[intercept.script]
url="%s/app.js"
resource_type="Script"
stage="Response"
replace_from="window.original=true"
replace_to="window.rewritten=true"
[intercept.mock]
url="%s/api/fixture"
resource_type="Fetch"
stage="Request"
body="mocked"
`, srv.URL, srv.URL)
	write(filepath.Join(mod, "mod.toml"), manifest)
	port := freePort()
	rpc("scan_apps", map[string]any{})
	rpc("apply_mod", map[string]any{"mod_path": mod, "app": "chrome", "isolated": true, "url": srv.URL + "/", "port": json.Number(port)})
	rpc("attach_app", map[string]any{"app": "chrome", "isolated": true, "tab": srv.URL})
	rpc("inspect_runtime", map[string]any{"app": "chrome", "isolated": true, "tab": srv.URL, "probes": []string{"dom"}})
	rpc("heal_mod", map[string]any{"app": "chrome", "isolated": true, "tab": srv.URL, "mod": mod})

	eval := func(expr string) string {
		return rpc("eval_in_app", map[string]any{"app": "chrome", "isolated": true, "expression": expr, "target": srv.URL})
	}
	got := eval(`[!!window.rewritten, !!window.original, await window.ready, window.check,!!window.__voodoo.sidecar, window.relayDenied]`)
	t.Log(got)
	t.Log(rpc("manage_intercepts", map[string]any{"app": "chrome", "isolated": true, "action": "list"}))
	if hits.Load() != 0 || !strings.Contains(got, `[true,false,"mocked",42,false,true]`) {
		t.Errorf("unexpected result; origin hits %d", hits.Load())
	}
	denied := eval(fmt.Sprintf(`await Promise.all(["relay","state/obsidian/private","stop"].map(
	  p=>fetch("http://127.0.0.1:%s/api/"+p,{method:"POST",body:"{}"}).then(r=>r.status,()=>403)))`, sidecarPort))
	var access struct{ Value []int }
	if json.Unmarshal([]byte(denied), &access) != nil || len(access.Value) != 3 {
		t.Fatal(denied)
	}
	for _, code := range access.Value {
		if code != http.StatusUnauthorized && code != http.StatusForbidden {
			t.Fatal("page accessed a protected route", denied)
		}
	}
	many := eval(`(await Promise.all(Array.from({length:72},()=>fetch('/api/fixture').then(r=>r.text())))).filter(x=>x==='mocked').length`)
	if hits.Load() != 0 || !strings.Contains(many, `"value":72`) {
		t.Errorf("concurrent origin hits: %d", hits.Load())
	}
	for _, action := range []string{"disable", "enable"} {
		rpc("manage_intercepts", map[string]any{"app": "chrome", "isolated": true, "name": "mock", "action": action})
		body := eval("await fetch('/api/fixture').then(r=>r.text())")
		if strings.Contains(body, "mocked") != (action == "enable") {
			t.Error(action, body)
		}
	}
	if hits.Swap(0) != 1 {
		t.Error("expected exactly one unmocked origin hit while disabled")
	}
	rpc("rollback_mod", map[string]any{"app": "chrome", "isolated": true})
	eval("window.originalDate=Date;return true")
	cli("apply", "mods/time-sandbox", "chrome", "--isolated", "--tab", srv.URL)
	got = eval(`const slider=document.querySelector("[data-voodoo-mod=time-sandbox] input");
	  slider.value=60;
	  slider.dispatchEvent(new Event("input"));
	  return [Math.round((Date.now()-originalDate.now())/1000), +new Date(0),
	    await fetch('/api/time?offset=3600').then(r=>r.json()).then(data=>data.offset)]`)
	t.Log(got)
	if !strings.Contains(got, "[3600,0,3600]") || hits.Load() != 0 {
		t.Errorf("time sandbox origin hits: %d", hits.Load())
	}
	t.Log(cli("undo", "chrome", "--isolated"))
	if got := eval("[Date===originalDate,document.querySelectorAll('[data-voodoo]').length]"); !strings.Contains(got, `[true,0]`) {
		t.Error(got)
	}
	cli("apply", "mods/canvas-companion", "chrome", "--isolated", "--tab", srv.URL)
	got = eval(`const button = document.querySelector("[data-voodoo-mod=canvas-companion]");
	  const c = button.querySelector("canvas"), ctx = c.getContext("2d");
	  window.dispatchEvent(new Event("resize"));
	  button.click();
	  return [ctx.getImageData(c.width/2,c.height/2,1,1).data[3],
	    ctx.getImageData(0,0,1,1).data[3],button.getAttribute("aria-expanded")]`)
	if !strings.Contains(got, `[255,0,"true"]`) {
		t.Error("companion rendering or toggle", got)
	}
	cli("undo", "chrome", "--isolated")
	// A rejected concurrent apply must never replace the winning keeper's script.
	var contenders [4]*exec.Cmd
	for i := range contenders {
		script := filepath.Join(root, fmt.Sprintf("race-%d.js", i))
		write(script, "voodoo.mount(document.createElement('span')).textContent=voodoo.script;")
		contenders[i] = exec.CommandContext(ctx, exe, "inject", "chrome", script, "--isolated", "--tab", srv.URL)
		if err := contenders[i].Start(); err != nil {
			t.Fatal(err)
		}
	}
	for _, cmd := range contenders {
		_ = cmd.Wait()
	}
	owner := target.LoadSessions()[target.SessionKey("chrome", true)]
	if got := eval("document.querySelector('span[data-voodoo]')?.textContent"); owner.KeeperPID == 0 || !strings.Contains(got, filepath.Base(owner.ScriptPath)) {
		t.Fatalf("keeper %q disagrees with visible script %s", owner.ScriptPath, got)
	}
	cli("undo", "chrome", "--isolated")
	closeTargets()
	if appFilter := os.Getenv("VOODOO_LIVE_ELECTRON"); appFilter == "1" || appFilter == "obsidian" || appFilter == "discord" {
		vault := filepath.Join(root, "vault")
		write(filepath.Join(vault, "Shared.md"), "Seed")
		write(filepath.Join(vault, "Private.md"), "Private")
		cfg := fmt.Sprintf(`{"vaults":{"0123456789abcdef":{"path":%q,"ts":%d,"open":true}}}`, vault, time.Now().UnixMilli())
		for _, dir := range []string{"", "obsidian"} {
			write(filepath.Join(cdp.ProfileDir("obsidian"), dir, "obsidian.json"), cfg)
		}
		for _, app := range []string{"obsidian", "discord"} {
			if appFilter != "1" && appFilter != app {
				continue
			}
			port := freePort()
			cli("attach", app, "--isolated", "--port", port)
			check := func(body string) {
				t.Helper()
				expr := `(async () => {
				  const wait = async fn => {
				    for (let i=0; i<150; i++) {
				      if (fn()) return;
				      await new Promise(r => setTimeout(r, 100));
				    }
				    throw Error("Timed out waiting for " + fn);
				  };
				` + body + `;return true})()`
				result := rpc("eval_in_app", map[string]any{"app": app, "isolated": true, "expression": expr})
				if !strings.Contains(result, `"value":true`) {
					t.Fatal(result)
				}
			}
			if app == "obsidian" {
				check(`await wait(() => window.app?.workspace?.layoutReady);
				  await app.workspace.getLeaf().openFile(app.vault.getAbstractFileByPath("Shared.md"));
				  await wait(() => document.querySelector(".cm-content"))`)
			} else {
				check(`await wait(() => document.readyState === "complete" && window.webpackChunkdiscord_app)`)
			}
			if !strings.Contains(cli("inspect", app, "--dom", "--isolated", "--port", port), "\"dom\"") {
				t.Fatal("missing DOM")
			}
			cli("clone", app, "--out", filepath.Join(root, "clone-"+app), "--isolated", "--duration", "100ms")

			for _, mod := range []string{"cursor-party", "discord-obsidian-fusion", "telemetry-shield", "canvas-companion"} {
				if app != "discord" && mod == "telemetry-shield" {
					continue
				}
				out := cli("apply", "mods/"+mod, app, "--isolated", "--port", port)
				if !strings.Contains(out, `"pages"`) {
					t.Error(out)
				}
				var health struct {
					Status    string
					ModActive bool
				}
				result := cli("heal", "mods/"+mod, app, "--isolated", "--duration", "100ms")
				if json.Unmarshal([]byte(result), &health) != nil || !health.ModActive || health.Status != "healthy" {
					t.Fatal(result)
				}
				t.Log(app, mod, cli("undo", app, "--isolated"))
				check(`await wait(() => !document.querySelector("[data-voodoo]"))`)
			}
			if app == "obsidian" {
				check(`await app.workspace.openPopoutLeaf().openFile(app.vault.getAbstractFileByPath("Shared.md"));
				  await wait(() => app.workspace.getLeavesOfType("markdown").length === 2)`)
				cli("apply", "mods/obsidian-live-coop", app, "--isolated")
				check(`const leaves = app.workspace.getLeavesOfType("markdown");
				  const a = leaves.find(l => l.containerEl.ownerDocument === document);
				  const b = leaves.find(l => l !== a);
				  const buttons = leaves.map(l => l.containerEl.ownerDocument.querySelector("[data-voodoo-mod=obsidian-live-coop]"));
				  buttons.forEach(button => button.click());
				  await wait(() => buttons.every(button => button.textContent.startsWith("Live")));
				  a.view.editor.replaceRange("Alpha ", {line:0,ch:0});
				  await wait(() => b.view.editor.getValue() === "Alpha Seed");
				  b.view.editor.replaceRange("Beta ", {line:0,ch:0});
				  b.view.editor.setCursor({line:0,ch:3});
				  await wait(() => a.view.editor.getValue() === "Beta Alpha Seed" && document.querySelector(".v-coop-caret")?.hidden === false);
				  // Expose the gap between editor clearing and Obsidian switching file paths.
				  const unload = b.view.onUnloadFile;
				  b.view.onUnloadFile = async function(...args) {
				    await unload.apply(this,args);
				    await new Promise(r => setTimeout(r,380));
				  };
				  await b.openFile(app.vault.getAbstractFileByPath("Private.md"));
				  await wait(() => buttons.every(button => !button.textContent.startsWith("Live")));
				  if (b.view.editor.getValue() !== "Private" || a.view.editor.getValue() !== "Beta Alpha Seed") throw Error("Note corrupted")`)
				cli("undo", app, "--isolated")
				check(`await wait(() => app.workspace.getLeavesOfType("markdown").every(l => !l.containerEl.ownerDocument.querySelector("[data-voodoo]")))`)
			}
			closeTargets()
		}
	}
}

// Discord can launch a non-CDP browser. Only its crash handler carries the temporary profile path.
const closeDiscordHandoff = `
$ErrorActionPreference = 'Stop'
$profiles = 'Google\Chrome','Microsoft\Edge','BraveSoftware\Brave-Browser' | ForEach-Object {
	'"--user-data-dir=' + (Join-Path $env:LOCALAPPDATA "$_\User Data") + '"'
}
$apps = Get-CimInstance Win32_Process -Filter "Name='chrome.exe' OR Name='msedge.exe' OR Name='brave.exe'"
foreach ($child in $apps) {
	if ($child.CommandLine -notmatch ' --type=crashpad-handler ' -or
	    !($profiles | Where-Object { $child.CommandLine.Contains($_) })) { continue }
	$owner = $apps | Where-Object { $_.ProcessId -eq $child.ParentProcessId }
	if ($owner.CommandLine -notmatch ' --single-argument https://discord\.com/handoff\?') { continue }
	$p = Get-Process -Id $owner.ProcessId -ErrorAction SilentlyContinue
	if (!$p -or $p.StartTime -gt $child.CreationDate) { continue }
	if (!$p.CloseMainWindow() -or !$p.WaitForExit(10000)) { throw 'test handoff browser did not exit' }
	'Closed the isolated Discord handoff browser'
}
`
