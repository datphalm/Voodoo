package chromium

import (
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

// A copy of this test binary supplies only the loopback discovery responses.
// The owning test removes the marker on exit. A deadline also bounds the
// child lifetime if the test itself is interrupted.
func TestMain(m *testing.M) {
	if !slices.Contains(os.Args, "--test-browser-fixture") {
		os.Exit(m.Run())
	}
	port := cdp.FlagValue(strings.Join(os.Args, " "), "--remote-debugging-port=")
	mux := http.NewServeMux()
	mux.HandleFunc("/json/version", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"webSocketDebuggerUrl":"ws://127.0.0.1:%s/browser"}`, port)
	})
	mux.HandleFunc("/json/list", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `[{"type":"page","url":"about:blank","id":"first"},{"type":"page","url":"about:blank","id":"second"}]`)
	})
	server := &http.Server{Addr: "127.0.0.1:" + port, Handler: mux}
	go func() {
		for until := time.Now().Add(30 * time.Second); time.Now().Before(until); {
			if _, err := os.Stat("keep-open"); err != nil {
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		_ = server.Close()
	}()
	_ = server.ListenAndServe()
}

func TestInitialTabFailureReapsOnlyNewBrowser(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(key, root)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bin, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "chrome")
	if runtime.GOOS == "windows" {
		path += ".exe"
	}
	if err := os.WriteFile(path, bin, 0700); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(root, "keep-open")
	if err := os.WriteFile(marker, nil, 0600); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	t.Cleanup(func() {
		_ = os.Remove(marker)
		for until := time.Now().Add(8 * time.Second); time.Now().Before(until); {
			if cdp.ListenerPID(port) == 0 && os.Remove(path) == nil {
				return
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Error("browser fixture did not exit")
	})
	app := browserApp("chrome", "Google Chrome", path)
	opts := target.AttachOptions{Port: port, Tab: "missing", ExtraArgs: []string{"--test-browser-fixture"}}
	d := New()
	miss := func() {
		t.Helper()
		if _, err := d.Attach(t.Context(), app, opts); err == nil || !strings.Contains(err.Error(), "matched 0 tabs") {
			t.Fatalf("expected selection failure, got %v", err)
		}
	}
	miss()
	if cdp.ListenerPID(port) != 0 || len(target.LoadSessions()) != 0 {
		t.Fatal("failed launch left a listener or published a session")
	}
	opts.Tab = "second"
	res, err := d.Attach(t.Context(), app, opts)
	if err != nil || res.Reused || len(res.Targets) != 1 || res.Targets[0].ID != "second" {
		t.Fatalf("retry: %+v %v", res, err)
	}
	// A subsequent command must rediscover the explicitly selected binary,
	// even if a different installation wins normal browser discovery.
	t.Setenv("PATH", "")
	if runtime.GOOS == "windows" {
		t.Setenv("ProgramFiles", root)
		other := filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe")
		if err := os.MkdirAll(filepath.Dir(other), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(other, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	app, matched, err := Resolve(t.Context(), path)
	if err != nil || !matched || cdp.IndexOfPID(app.Running, res.PID) < 0 {
		t.Fatalf("missing running browser at an explicit path: %+v %v", app.Running, err)
	}
	opts.Tab = "missing"
	miss()
	if cdp.ListenerPID(port) != res.PID {
		t.Fatal("selection failure closed a reused browser")
	}
}
