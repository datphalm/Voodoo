// Package livechrome owns one installed Chrome instance and an ephemeral loopback origin.
package livechrome

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"syscall"
	"testing"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/chromium"
	"voodoo/internal/target"
)

type Browser struct {
	App     target.App
	Session target.Session
	Page    *cdp.Page
	URL     string
}

func Start(t testing.TB, ctx context.Context, flags ...string) *Browser {
	t.Helper()
	app, ok, err := chromium.Resolve(ctx, "chrome")
	if !ok || err != nil || len(app.Running) > 0 {
		t.Fatalf("need installed, idle Chrome: %v (%d running)", err, len(app.Running))
	}
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", dir)
	t.Setenv("APPDATA", dir)
	app.UserDataDir = cdp.ProfileDir(app.ID)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		switch r.URL.Path {
		case "/":
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprint(w, `<!doctype html><title>Voodoo checks</title><main><button id="save">Save</button></main>`)
		case "/data":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"value":"original"}`)
		case "/redirect":
			http.Redirect(w, r, "/data", http.StatusFound)
		case "/binary":
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write([]byte{8, 3})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(site.Close)
	if len(flags) == 0 {
		flags = []string{"--headless=new"}
	}
	flags = append(flags, "--disable-background-networking", "--disable-sync")
	res, err := chromium.New().Attach(ctx, app, target.AttachOptions{Isolated: true, URL: site.URL, ExtraArgs: flags})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if !res.Isolated || cdp.ListenerPID(res.Port) != res.PID || !strings.EqualFold(cdp.FlagValue(cdp.CommandLine(res.PID), "--user-data-dir="), app.UserDataDir) {
			t.Error("cannot verify test browser ownership")
			return
		}
		// The process can lose its command line and listener while Windows
		// still has files open in the profile owned by t.TempDir.
		process, err := syscall.OpenProcess(syscall.SYNCHRONIZE, false, uint32(res.PID))
		if err != nil {
			t.Error(err)
			return
		}
		defer syscall.CloseHandle(process)
		cleanup, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		c, err := cdp.DialCDP(cleanup, res.BrowserWSURL)
		if err != nil {
			t.Error(err)
			return
		}
		_ = c.Call(cleanup, "", "Browser.close", nil, nil)
		_ = c.Close()
		const waitMS = uint32(90 * time.Second / time.Millisecond)
		if status, err := syscall.WaitForSingleObject(process, waitMS); err != nil || status != syscall.WAIT_OBJECT_0 {
			t.Errorf("waiting for owned Chrome: status %d, %v", status, err)
			return
		}
		for cdp.CommandLine(res.PID) != "" || cdp.ListenerPID(res.Port) == res.PID {
			select {
			case <-cleanup.Done():
				t.Error("owned Chrome did not exit")
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	})
	s := target.LoadSessions()["chrome:isolated"]
	if len(res.Targets) != 1 || s.PID != res.PID || s.Port == 0 || s.BrowserWSURL != res.BrowserWSURL {
		t.Fatal("missing owned endpoint")
	}
	s.TabID = res.Targets[0].ID
	app, ok, err = chromium.Resolve(ctx, app.ExePath)
	if !ok || err != nil || len(app.Running) != 1 || !app.Running[0].Isolated || app.Running[0].CDPPort != s.Port {
		t.Fatalf("isolated discovery: %v %+v", err, app.Running)
	}
	p, err := cdp.OpenPage(ctx, s, "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	for {
		v, err := p.Eval(ctx, "document.querySelector('#save')?.textContent")
		if err == nil && string(v) == `"Save"` {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("fixture not ready", err)
		case <-time.After(25 * time.Millisecond):
		}
	}
	return &Browser{app, s, p, site.URL}
}
