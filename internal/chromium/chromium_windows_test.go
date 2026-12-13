package chromium

import (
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
