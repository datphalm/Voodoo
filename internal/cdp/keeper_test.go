package cdp

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

func TestDryRunDoesNotAttach(t *testing.T) {
	// A Runtime without a Connect function fails immediately if dry-run touches CDP.
	var rt Runtime
	got, err := rt.Inject(t.Context(), target.App{ID: "chrome", Kind: target.KindChromium}, target.InjectOptions{Mod: &target.AppliedMod{}, DryRun: true})
	if err != nil || !got.DryRun || !got.Isolated || got.PID != 0 {
		t.Fatalf("%+v: %v", got, err)
	}
}

func TestKeeperValidationAndShutdown(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(key, dir)
	}
	failed := errors.New("attach unavailable")
	d := Runtime{Connect: func(context.Context, target.App, target.AttachOptions) (*target.AttachResult, error) {
		return nil, failed
	}}
	browser := target.App{ID: "chrome", Kind: target.KindChromium}
	app := target.App{ID: "obsidian", Kind: target.KindElectron, Running: []target.ProcInfo{{PID: os.Getpid()}}}
	for _, opts := range []target.InjectOptions{
		{Mode: target.ModeAsar}, {ScriptPath: dir}, {}, {Mod: &target.AppliedMod{}, Attach: target.AttachOptions{URL: "data:x"}},
		{Mod: &target.AppliedMod{}, DryRun: true, Attach: target.AttachOptions{Port: -1}},
		{Mod: &target.AppliedMod{}, DryRun: true, Attach: target.AttachOptions{Relaunch: true}},
	} {
		if _, err := d.Inject(ctx, browser, opts); err == nil || errors.Is(err, failed) {
			t.Fatal("accepted invalid injection", opts)
		}
	}
	if _, err := d.Inject(ctx, app, target.InjectOptions{Mod: &target.AppliedMod{}, Attach: target.AttachOptions{URL: "https://example.test"}}); err == nil || errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := d.Inject(ctx, app, target.InjectOptions{Mod: &target.AppliedMod{}}); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := d.Inspect(ctx, app, target.InspectOptions{}); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := d.Eval(ctx, app, target.EvalOptions{Expression: " "}); err == nil || errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, err := d.Eval(ctx, app, target.EvalOptions{Expression: "42"}); !errors.Is(err, failed) {
		t.Fatal(err)
	}
	if _, done, err := UndoLive(ctx, app, target.UndoOptions{}); done || err != nil {
		t.Fatal(done, err)
	}
	path := filepath.Join(dir, "hud.js")
	k := keeperConfig{AppID: app.ID, ScriptPath: path, WSURL: "ws://127.0.0.1:1/old"}
	if err := k.run(ctx, true); !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("void 0"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := k.run(ctx, true); err == nil || !strings.Contains(err.Error(), "session changed") {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if err := k.run(cancelled, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Bundle(cancelled, app, path, nil, true); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if bundle, err := Bundle(ctx, app, path, []byte("void 0"), false); err != nil || !strings.Contains(bundle, "app://obsidian.md/") {
		t.Fatal(err)
	}
	if err := target.SaveAppliedMod(target.AppliedMod{AppID: app.ID, EntryPath: path, Mode: target.ModeCDP}); err != nil {
		t.Fatal(err)
	}
	ClearStaleAppliedMod(app.ID, false, path)
	if len(target.LoadAppliedMods()) != 1 {
		t.Fatal("active record cleared")
	}
	ClearStaleAppliedMod(app.ID, false, path+".other")
	if len(target.LoadAppliedMods()) != 0 {
		t.Fatal("stale mod record")
	}
	if _, err := NewManaged(ctx, target.Session{KeeperToken: "other"}, InstallRequest{}, &sidecar.Info{ControlToken: "mine"}); err == nil {
		t.Fatal("claimed another session")
	}
	if _, err := NewManaged(ctx, target.Session{}, InstallRequest{}, &sidecar.Info{}); err == nil {
		t.Fatal("attached without URL")
	}
	if _, err := managedIntercepts(ctx, target.Session{KeeperToken: "expired"}, "list", ""); err == nil {
		t.Fatal("stale control token")
	}
	if _, _, err := stopManaged(cancelled, target.Session{Managed: true}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, ok, err := stopManaged(ctx, target.Session{Managed: true}); err != nil || ok {
		t.Fatal(ok, err)
	}
}

func TestKeeperControlBoundary(t *testing.T) {
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "LOCALAPPDATA", "APPDATA"} {
		t.Setenv(key, dir)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	ls := &liveSession{}
	addr, token, stop, _, _, err := startKeeperServer(ls)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	s := target.Session{KeeperAddr: addr, KeeperToken: token}
	if _, _, err := notifyKeeper(ctx, s); err == nil || !strings.Contains(err.Error(), "progress") {
		t.Fatal("startup conflict", err)
	}
	for _, tc := range []struct {
		path, token string
		ready       bool
		status      int
	}{
		{"/undo", "wrong", true, 401}, {"/undo", token, false, 409}, {"/absent", token, true, 404}, {"/intercepts", token, true, 400},
	} {
		ls.ready.Store(tc.ready)
		req, err := http.NewRequestWithContext(ctx, "POST", "http://"+addr+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Voodoo-Token", tc.token)
		resp, err := keeperHTTP.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != tc.status {
			t.Fatal(tc.path, resp.StatusCode)
		}
	}
	stop()
	if _, ok, err := notifyKeeper(ctx, s); err != nil || ok {
		t.Fatal("dead listener", ok, err)
	}
	cancel()
	if _, _, err := notifyKeeper(ctx, s); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, addr := range []string{"localhost:1", "127.0.0.1:0", "127.0.0.1:65536", "example.test:443", "127.0.0.1:1/x"} {
		s.KeeperAddr = addr
		if validKeeper(s) {
			t.Fatal(addr)
		}
	}
}
