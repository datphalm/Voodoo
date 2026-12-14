package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"voodoo/internal/sandbox"
	"voodoo/internal/target"
)

func TestDoctorReport(t *testing.T) {
	isolateCLI(t)
	path := filepath.Join(t.TempDir(), "report.json")
	if err := runV3(t.Context(), "doctor", []string{"--json", "--out", path}); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var report struct {
		Version, Go, Platform string
		Checks                []check
	}
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatal(err)
	}
	if report.Version != target.Version || report.Go != runtime.Version() || report.Platform != runtime.GOOS+"/"+runtime.GOARCH {
		t.Fatalf("wrong platform report: %s", data)
	}
	required := []string{"version", "Chromium", "CDP", "Sidecar", "WAL", "VDP android", "VDP fsclip", "VDP audio", "VDP sysmon"}
	required = append(required, map[string][]string{
		"windows": {"UIA", "WASAPI", "DWM"},
		"linux":   {"AT-SPI", "DWM / WASAPI"},
		"darwin":  {"AX", "DWM / WASAPI"},
	}[runtime.GOOS]...)
	for _, name := range required {
		if !slices.ContainsFunc(report.Checks, func(c check) bool { return c.Name == name }) {
			t.Errorf("missing %s", name)
		}
	}
	var human bytes.Buffer
	if err := printChecks(&human, report.Checks); err != nil {
		t.Fatal(err)
	}
	for _, c := range report.Checks {
		if c.Detail == "" || c.Status == "" || (c.Status == "error" || c.Status == "warn") && c.Fix == "" ||
			!strings.Contains(human.String(), c.Detail) || !strings.Contains(human.String(), c.Fix) {
			t.Errorf("incomplete check %+v", c)
		}
	}
	if _, err := os.Lstat(target.DataDir()); !os.IsNotExist(err) {
		t.Fatalf("doctor created local state: %v", err)
	}
	if runtime.GOOS != "windows" {
		st, err := os.Stat(path)
		if err != nil || st.Mode().Perm()&0077 != 0 {
			t.Fatal("report must be private")
		}
	}
}

func TestDoctorRedactedRoomStatus(t *testing.T) {
	data, err := sandbox.Doctor(map[string]any{"running": true, "port": 17890, "roomList": map[string]int{"token": 3}})
	if err != nil || bytes.Contains(data, []byte("3")) {
		t.Fatalf("expected redacted count, got %s (%v)", data, err)
	}
	var s sidecarHealth
	if err := json.Unmarshal(data, &s); err != nil || sidecarCheck(s, 0).Status != "ok" {
		t.Fatalf("redacted status: %s (%v)", data, err)
	}
}

func TestDoctorServices(t *testing.T) {
	isolateCLI(t)
	for input, want := range map[string]string{"verified": "ok", "absent": "idle", "error": "error", "": "error"} {
		if c := walCheck(input); c.Status != want {
			t.Fatalf("wal %q gave %+v", input, c)
		}
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if c := sidecarCheck(sidecarHealth{}, port); c.Status != "warn" {
		t.Fatalf("unexpected occupied listener: %+v", c)
	}
	if c := sidecarCheck(sidecarHealth{Running: true, Port: port}, port); c.Status != "ok" {
		t.Fatal(c)
	}
	if c := sidecarCheck(sidecarHealth{}, 0); c.Status != "idle" {
		t.Fatal(c)
	}
	if err := os.MkdirAll(target.DataDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target.DataDir(), "sidecar.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if c := sidecarCheck(sidecarHealth{}, 0); c.Status != "warn" || !strings.Contains(c.Detail, "Saved") {
		t.Fatal(c)
	}
}

func TestDoctorCDP(t *testing.T) {
	if got := browserChecks(t.Context(), nil, nil, nil); got[0].Status != "warn" || got[1].Status != "idle" {
		t.Fatal(got)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/json/version" {
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
		fmt.Fprintf(w, `{"webSocketDebuggerUrl":"ws://%s/devtools/browser/sensitive"}`, r.Host)
	}))
	defer srv.Close()
	apps := []target.App{{ID: "chrome", ExePath: "example", Running: []target.ProcInfo{{Isolated: true, CDPPort: srv.Listener.Addr().(*net.TCPAddr).Port}}}}
	if got := browserChecks(t.Context(), apps, nil, nil); got[0].Status != "ok" || got[1].Status != "ok" || strings.Contains(got[1].Detail, "sensitive") {
		t.Fatal(got)
	}
	srv.Close()
	if got := browserChecks(t.Context(), apps, nil, nil); got[1].Status != "warn" {
		t.Fatal(got)
	}
}

func TestDoctorFindsDriversWithoutLaunching(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("PATH", t.TempDir())
	name := "voodoo-driver-fsclip"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte("inert fixture"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, c := range driverChecks(dir) {
		if (c.Name == "VDP fsclip") != (c.Status == "ok") {
			t.Fatal(c)
		}
	}
}
