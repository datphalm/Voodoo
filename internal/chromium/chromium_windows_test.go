package chromium

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

func TestRejectUnsafeAttach(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", root)
	for _, b := range browsers {
		missing := filepath.Join(root, filepath.Base(b.path))
		if _, ok, err := Resolve(t.Context(), missing); !ok || err == nil {
			t.Fatalf("%q silently resolved to an installed browser", missing)
		}
		app := browserApp(b.id, b.name, missing)
		app.Running = []target.ProcInfo{{PID: 1, Isolated: true, IsMain: true}}
		if app.UserDataDir != filepath.Join(root, "voodoo", "profiles", b.id) {
			t.Fatalf("unexpected profile %q", app.UserDataDir)
		}
		for _, opts := range []target.AttachOptions{{Relaunch: true}, {URL: "file:///local"}, {URL: "https://user@site.test"}, {}} {
			if _, err := New().Attach(t.Context(), app, opts); err == nil {
				t.Errorf("accepted %+v with a locked profile", opts)
			}
		}
	}
	for _, name := range []string{"user-data-dir", "profile-directory", "remote-debugging-address", "remote-debugging-port", "remote-debugging-pipe", "remote-allow-origins"} {
		opts := target.AttachOptions{ExtraArgs: []string{"--" + name + "=alternate"}}
		if _, err := cdp.Launch(t.Context(), target.App{}, opts, "", nil, nil); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Errorf("accepted reserved option %s: %v", name, err)
		}
	}
}

func TestEmbeddedRequiresMatchingPort(t *testing.T) {
	app := target.App{ID: "webview2-100", ActivePort: 9223, Kind: target.KindChromium}
	for _, opts := range []target.AttachOptions{{}, {Port: 9222}, {Port: 9223, Isolated: true}} {
		if _, err := New().Attach(t.Context(), app, opts); err == nil || !strings.Contains(err.Error(), "--port 9223") {
			t.Errorf("unexpected result for %+v: %v", opts, err)
		}
	}
}

func TestResolveAndRefuseForeignProfiles(t *testing.T) {
	d := New()
	if d.Name() != "chromium" {
		t.Fatal(d.Name())
	}
	root := t.TempDir()
	for _, key := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
		t.Setenv(key, "")
	}
	path := filepath.Join(root, "chrome.exe")
	if err := os.WriteFile(path, []byte("not launched"), 0600); err != nil {
		t.Fatal(err)
	}
	app, matched, err := Resolve(t.Context(), path)
	if err != nil || !matched || app.ExePath != path || app.ID != "chrome" {
		t.Fatal(app, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := Resolve(ctx, path); err != context.Canceled {
		t.Fatal("cancelled discovery", err)
	}
	if _, ok, err := Resolve(t.Context(), "unrelated-app"); ok || err != nil {
		t.Fatal("foreign application resolved")
	}
	embedded := target.App{ID: "cef-2", Kind: target.KindChromium, ActivePort: 65533}
	if _, err := d.Undo(t.Context(), embedded, target.UndoOptions{Isolated: true}); err == nil {
		t.Fatal("embedded isolated undo")
	}
	if _, err := d.Attach(t.Context(), embedded, target.AttachOptions{Port: 65533, URL: "chrome://dino/"}); err == nil {
		t.Fatal("embedded runner")
	}
	if _, err := d.Attach(t.Context(), embedded, target.AttachOptions{Port: 65533}); err == nil {
		t.Fatal("unverified embedded listener")
	}
	app.UserDataDir = path
	if _, err := d.Attach(t.Context(), app, target.AttachOptions{}); err == nil {
		t.Fatal("used a file as profile")
	}
	app.UserDataDir = filepath.Join(root, "private")
	if _, err := d.Attach(t.Context(), app, target.AttachOptions{ExtraArgs: []string{"--remote-debugging-port=2"}}); err == nil {
		t.Fatal("untrusted custom endpoint")
	}
}
