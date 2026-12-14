package electron

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

type scannedApps struct {
	*Driver
	list []target.App
}

func (s scannedApps) Scan(context.Context) ([]target.App, error) { return s.list, nil }

func TestDiscoveryAndResolution(t *testing.T) {
	root := privateData(t)
	d := New()
	if d.Name() != "electron" {
		t.Fatal(d.Name())
	}
	ctx := t.Context()
	for _, name := range []string{"first", "second", "third"} {
		app := filepath.Join(root, name)
		for _, version := range []string{"app-2.9", "app-2.10"} {
			dir := filepath.Join(app, version)
			res := resourcesPath(dir)
			if err := os.MkdirAll(res, 0700); err != nil {
				t.Fatal(err)
			}
			exe := filepath.Join(dir, "VoodooDemo.exe")
			put(t, exe, append(append(bytes.Clone(fuseSentinel), 1, 6), "i0r?00"...))
			if err := os.Truncate(exe, 16<<20); err != nil {
				t.Fatal(err)
			}
			buildTestAsar(t, filepath.Join(res, "app.asar"), `{"name":"internal","productName":"Three demos","version":"2.10"}`, nil)
		}
	}
	apps, err := d.Scan(ctx)
	if err != nil {
		t.Fatal(err)
	}
	owned := make([]target.App, 0, 3)
	for _, a := range apps {
		if !strings.HasPrefix(a.ExePath, root+string(filepath.Separator)) {
			continue
		}
		if !strings.Contains(a.ExePath, "app-2.10") || a.Name != "Three demos" || a.Version != "2.10" || !a.Fuses.Present || !a.HasAsarIntegrityHeader {
			t.Fatal(a)
		}
		for _, seen := range owned {
			if seen.ID == a.ID {
				t.Fatalf("duplicate ID %q", a.ID)
			}
		}
		owned = append(owned, a)
	}
	if len(owned) != 3 {
		t.Fatal("expected three owned installs", len(owned))
	}
	t.Logf("read-only discovery: %d installed and %d private versioned fixtures", len(apps)-len(owned), len(owned))
	cached := scannedApps{d, append(owned, target.App{ID: "code", Name: "Editor"})}
	for _, q := range []string{"", "voodoodem", "missing app"} {
		if _, err := ResolveApp(ctx, cached, q); err == nil {
			t.Fatal("ambiguous or missing query", q)
		}
	}
	for _, q := range []string{"vscode", "edi", "CODE"} {
		if a, err := ResolveApp(ctx, cached, q); err != nil || a.ID != "code" {
			t.Fatal(a, err)
		}
	}
	if a, err := ResolveApp(ctx, cached, owned[0].ExePath); err != nil || a.Version != "2.10" {
		t.Fatal(a, err)
	}
	other := filepath.Join(root, "other.exe")
	if _, err := AppFromExe(other); err == nil {
		t.Fatal("missing executable")
	}
	put(t, other, []byte("tiny"))
	if _, err := AppFromExe(other); err == nil {
		t.Fatal("non-Electron executable")
	}
	if _, err := ReadFuses(os.Args[0]); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFuses(other + ".missing"); err == nil {
		t.Fatal("missing fuse source")
	}
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := ResolveApp(cancelCtx, d, "ignored"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestNativeEndpointOwnership(t *testing.T) {
	root := privateData(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/json/version" {
			fmt.Fprintf(w, `{"webSocketDebuggerUrl":"ws://%s/devtools/browser/owned"}`, r.Host)
			return
		}
		fmt.Fprint(w, "[]")
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	app := target.App{ID: "owner", Kind: target.KindElectron, ExePath: exe, UserDataDir: root}
	put(t, filepath.Join(root, "DevToolsActivePort"), []byte(strconv.Itoa(port)+"\n/devtools/browser/owned"))
	procs := []cdp.Process{{PID: os.Getpid(), ExePath: exe}, {PID: os.Getpid(), ExePath: filepath.Join(root, filepath.Base(exe))}}
	sessions := map[string]target.Session{"owner": {Port: 70000}}
	app.Running, app.ActivePort = matchAppProcesses(app, filepath.Dir(exe), procs, sessions)
	if len(app.Running) != 1 || app.ActivePort != port || !app.Running[0].IsMain || app.Running[0].CDPPort != port {
		t.Fatal(app.Running, app.ActivePort)
	}
	d := New()
	if res, err := d.Attach(t.Context(), app, target.AttachOptions{}); err != nil || !res.Reused || res.PID != os.Getpid() {
		t.Fatal(res, err)
	}
	app.ID, app.ActivePort = "locked", 0
	for _, o := range []target.AttachOptions{{}, {URL: "about:blank"}} {
		if _, err := d.Attach(t.Context(), app, o); err == nil {
			t.Fatal("unsafe attach")
		}
	}
	if _, err := stopRunningForPatch(app, false, "fixture"); err == nil {
		t.Fatal("live patch")
	}
	app.ID = "discord"
	if _, err := stopRunningForPatch(app, true, "fixture"); err == nil {
		t.Fatal("unsafe relaunch")
	}
	if _, err := d.Attach(t.Context(), app, target.AttachOptions{Relaunch: true}); err == nil {
		t.Fatal("unsafe primary profile")
	}
	app.Running = []target.ProcInfo{{PID: os.Getpid(), IsMain: true, Isolated: true}}
	if _, err := d.Attach(t.Context(), app, target.AttachOptions{}); err == nil {
		t.Fatal("missing endpoint")
	}
	app.ExePath = filepath.Join(root, "missing.exe")
	app.Running = nil
	if _, err := d.Attach(t.Context(), app, target.AttachOptions{}); err == nil {
		t.Fatal("missing executable")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := d.Attach(ctx, app, target.AttachOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := d.Inject(ctx, app, target.InjectOptions{Mode: target.ModeAsar}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestNativeProcessLifetime(t *testing.T) {
	if os.Getenv("VOODOO_ELECTRON_TEST_CHILD") == "1" {
		time.Sleep(15 * time.Second)
		return
	}
	cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestNativeProcessLifetime$")
	cmd.Env = append(cmd.Environ(), "VOODOO_ELECTRON_TEST_CHILD=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cmd.Process.Kill(); _ = cmd.Wait() }()
	pid := cmd.Process.Pid
	if len(livingPIDs([]int{pid})) != 1 {
		t.Fatal("owned child not running")
	}
	if err := terminateAppProcs([]target.ProcInfo{{PID: pid}}, time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if len(livingPIDs([]int{pid})) != 0 {
		t.Fatal("child survived")
	}
	if err := terminateAppProcs(nil, time.Second); err != nil {
		t.Fatal(err)
	}
}

func TestLayoutVariants(t *testing.T) {
	root := privateData(t)
	res := resourcesPath(root)
	pkg := filepath.Join(res, "app", "package.json")
	if err := os.MkdirAll(filepath.Dir(pkg), 0700); err != nil {
		t.Fatal(err)
	}
	put(t, pkg, []byte(`{"name":"direct"}`))
	if hasElectronResources(res) {
		t.Fatal("no chromium resources")
	}
	put(t, filepath.Join(root, "chrome_100_percent.pak"), nil)
	put(t, filepath.Join(root, "version"), []byte(" 2.1 "))
	if !hasElectronResources(res) {
		t.Fatal("missing unpacked app")
	}
	if got := InspectResources(res); !got.HasUnpackedApp || got.Name != "direct" || got.Version != "2.1" {
		t.Fatal(got)
	}
	put(t, filepath.Join(res, "build_info.json"), []byte(`{"version":"3.0"}`))
	if got := InspectResources(res); got.Version != "3.0" {
		t.Fatal(got)
	}
	if _, ok := buildApp(resolvedLayout{RootDir: root, ExePath: filepath.Join(root, "absent")}, nil, nil); ok {
		t.Fatal("missing desktop entry")
	}
	exe := filepath.Join(root, "owned.exe")
	put(t, exe, []byte("MZ"))
	if err := os.Truncate(exe, 16<<20); err != nil {
		t.Fatal(err)
	}
	hints := []installHint{{}, {Dir: root, Exe: exe}, {Dir: root}, {Dir: filepath.Join(root, ".update-hidden")}}
	if layouts := resolveLayouts(hints); len(layouts) != 1 || layouts[0].ExePath != exe {
		t.Fatal(layouts)
	}
	if got := cleanIconExePath(`"C:\Program Files\Owned.exe",0`); got != `C:\Program Files\Owned.exe` {
		t.Fatal(got)
	}
	if got := resolveUserDataDir("absent", "resources"); got != res {
		t.Fatal(got)
	}
	if got := slugify(" ..App $$$ Login! "); got != "app-login" {
		t.Fatal(got)
	}
}
