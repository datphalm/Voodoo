package cdp

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"voodoo/internal/target"
)

func TestDiscoveryBoundaries(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, dir)
	}
	if ActivePort("") != 0 || ActivePort(dir) != 0 {
		t.Fatal("found a phantom port")
	}
	for _, port := range []int{-1, 0, 65536, 9219} {
		if err := os.WriteFile(filepath.Join(dir, "DevToolsActivePort"), []byte(strconv.Itoa(port)+"\r\n/browser"), 0600); err != nil {
			t.Fatal(err)
		}
		want := 0
		if port == 9219 {
			want = port
		}
		if ActivePort(dir) != want {
			t.Fatal(port)
		}
		if want == 0 && port != 0 {
			if _, err := pickPort(port); err == nil {
				t.Fatal("invalid port")
			}
		}
	}
	for _, arg := range []string{"--remote-debugging-address=127.0.0.1", "/REMOTE-DEBUGGING-PORT=1", "--user-data-dir=other", "--profile-directory=other", "--remote-allow-origins=other", "--remote-debugging-pipe"} {
		if _, err := Launch(ctx, target.App{}, target.AttachOptions{ExtraArgs: []string{arg}}, dir, nil, nil); err == nil || !strings.Contains(err.Error(), "reserved") {
			t.Fatal(arg, err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Launch(canceled, target.App{}, target.AttachOptions{}, dir, nil, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	app := target.App{ID: "test", ExePath: filepath.Join(dir, "missing")}
	if _, err := Launch(ctx, app, target.AttachOptions{}, dir, nil, []string{"VOODOO_TEST=1"}); err == nil {
		t.Fatal("launched missing executable")
	}
	if _, _, err := Spawn(app.ExePath, nil, nil); err == nil {
		t.Fatal("spawned missing executable")
	}
	for _, val := range []string{"--a=x --a=y", "-- --a=x", "--a=\"broken", "a \t "} {
		if FlagValue(val, "--a=") != "" {
			t.Fatal(val)
		}
	}
	if _, ok := Reuse(ctx, app, target.AttachOptions{Port: 1}); ok || IndexOfPID(nil, 42) != -1 {
		t.Fatal("reused an unknown PID")
	}
	if err := os.MkdirAll(filepath.Join(target.DataDir(), "sessions.json"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := attached(app, 1, 2, false, true, dir, cdpVersionResponse{}, nil); err == nil {
		t.Fatal("lost session persist error")
	}
}

func TestLoopbackDiscoveryAndExit(t *testing.T) {
	ctx := t.Context()
	for _, raw := range []string{"http://127.0.0.1:1", "ws://user@127.0.0.1:1", "ws://127.0.0.1", "ws://localhost:1"} {
		if _, err := DialCDP(ctx, raw); err == nil {
			t.Fatal(raw)
		}
	}
	var served atomic.Bool
	dest := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { served.Store(true) }))
	defer dest.Close()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/json/version":
			fmt.Fprint(w, `{"webSocketDebuggerUrl":"ws://127.0.0.1:1/other"}`)
		case "/json/list":
			fmt.Fprint(w, `[{"type":"worker","id":"hidden"}]`)
		default:
			http.Redirect(w, r, dest.URL, http.StatusFound)
		}
	}))
	defer s.Close()
	port := s.Listener.Addr().(*net.TCPAddr).Port
	if _, err := pickPort(port); err == nil {
		t.Fatal("port collision")
	}
	if Alive(port) {
		t.Fatal("accepted mismatched endpoint")
	}
	if err := fetchCDPJSON(ctx, port, "/redirect", nil); err == nil || served.Load() {
		t.Fatal("followed discovery redirect")
	}
	if err := fetchCDPJSON(ctx, port, "/%", nil); err == nil {
		t.Fatal("invalid URL")
	}
	if got := waitForTargets(ctx, port, 0); len(got) != 1 || got[0].ID != "hidden" {
		t.Fatal(got)
	}
	for _, exit := range []error{nil, errors.New("child failed")} {
		done := make(chan error, 1)
		done <- exit
		if _, err := waitForCDP(ctx, port, time.Second, done); err == nil || !strings.Contains(err.Error(), "exited") {
			t.Fatal(err)
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := waitForCDP(canceled, port, time.Second, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if got := waitForTargets(canceled, port, time.Second); len(got) != 0 {
		t.Fatal(got)
	}
	if _, err := waitForCDP(ctx, port, 0, nil); err == nil || !strings.Contains(err.Error(), "timed out") {
		t.Fatal(err)
	}
	s.Close()
	if got, err := pickPort(port); err != nil || got != port {
		t.Fatal(got, err)
	}
}

func TestTabAndReceiptBoundaries(t *testing.T) {
	ctx := t.Context()
	for _, raw := range []string{"file:///private", "data:text/plain,1", "https://user@localhost", "http:///path"} {
		if ValidateURL(raw) == nil {
			t.Fatal(raw)
		}
	}
	pages := []target.CDPTarget{{Type: "worker"}, {Type: "page", ID: "a", URL: "https://a.invalid"}, {Type: "page", ID: "b", URL: "file:///b"}, {Type: "page", ID: "x", URL: "chrome://settings/"}}
	for _, opts := range []target.AttachOptions{{}, {Tab: "none"}, {URL: "chrome://dino/"}, {URL: "http://127.0.0.1:1/"}} {
		res := target.AttachResult{Targets: pages}
		if err := SelectTab(ctx, &res, opts, false); err == nil {
			t.Fatal(opts)
		}
	}
	if pageRank(pages[1]) <= pageRank(pages[2]) || pageRank(pages[2]) <= pageRank(pages[3]) {
		t.Fatal("unexpected target ranking")
	}
	if _, err := ClaimPage(ctx, target.Session{}, "", "graph", ""); err == nil {
		t.Fatal("unowned claim")
	}
}
