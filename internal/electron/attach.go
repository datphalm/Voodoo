package electron

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/target"
)

const cdpPollInterval = 80 * time.Millisecond

var cdpHTTP = &http.Client{Timeout: 600 * time.Millisecond}

type cdpVersionResponse struct {
	Browser              string `json:"Browser"`
	ProtocolVersion      string `json:"Protocol-Version"`
	V8Version            string `json:"V8-Version"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

func (d *Driver) Attach(ctx context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}

	if !opts.Relaunch {
		if res, ok := tryReuseSession(ctx, app, opts); ok {
			return res, nil
		}
	}

	mainProcs := filterProcsByIsolation(app.Running, false)
	if len(mainProcs) > 0 && !opts.Isolated {
		if !opts.Relaunch {
			return nil, fmt.Errorf(
				"%s is already running without CDP (main PID %d, %d process(es)); single-instance lock will reject debug attach — re-run with --relaunch to restart cleanly or --isolated for a parallel profile",
				app.ID, mainPIDOf(mainProcs), len(mainProcs),
			)
		}
		if err := terminateAppProcs(mainProcs, 2*time.Second); err != nil {
			return nil, fmt.Errorf("failed closing existing %s processes: %w", app.ID, err)
		}
	}

	port, err := pickPort(opts.Port)
	if err != nil {
		return nil, err
	}

	args := []string{
		"--remote-debugging-port=" + strconv.Itoa(port),
		"--remote-debugging-address=127.0.0.1",
	}

	userDataDir := app.UserDataDir
	var extraEnv []string
	if opts.Isolated {
		userDataDir = isolatedProfileDir(app.ID)
		if err := os.MkdirAll(userDataDir, 0o755); err != nil {
			return nil, err
		}
		args = append(args, "--user-data-dir="+userDataDir)
		extraEnv = isolatedEnv(app.ID, userDataDir)
		if strings.EqualFold(app.ID, "discord") || strings.EqualFold(filepath.Base(app.ExePath), "Discord.exe") {
			args = append(args, "--multi-instance")
		}
	}
	args = append(args, opts.ExtraArgs...)

	pid, exitCh, err := spawnDetached(app.ExePath, args, extraEnv)
	if err != nil {
		return nil, fmt.Errorf("launch %s: %w", app.ExePath, err)
	}

	ver, err := waitForCDP(ctx, port, opts.Timeout, exitCh)
	if err != nil {
		return nil, fmt.Errorf("%s (pid %d) CDP attach failed on 127.0.0.1:%d: %w", app.ID, pid, port, err)
	}

	targets := waitForTargets(ctx, port, 1500*time.Millisecond)
	if owner := listeningPIDOnPort(port); owner > 0 {
		pid = owner
	}
	_ = target.SaveSession(target.Session{
		AppID:        app.ID,
		PID:          pid,
		Port:         port,
		BrowserWSURL: ver.WebSocketDebuggerURL,
		ExePath:      app.ExePath,
		UserDataDir:  userDataDir,
		Isolated:     opts.Isolated,
	})

	return buildAttachResult(app.ID, app.ExePath, pid, port, false, opts.Isolated, userDataDir, ver, targets), nil
}

func tryReuseSession(ctx context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, bool) {
	port, sessPID, userDir := 0, 0, app.UserDataDir
	if opts.Isolated {
		userDir = isolatedProfileDir(app.ID)
		for _, p := range app.Running {
			if p.Isolated && p.IsMain && p.CDPPort > 0 {
				port = p.CDPPort
				break
			}
		}
		if sess, ok := target.LoadSessions()[target.SessionKey(app.ID, true)]; ok {
			if port == 0 && sess.Port > 0 {
				port = sess.Port
			}
			sessPID = sess.PID
		}
	} else {
		port = app.ActivePort
		if sess, ok := target.LoadSessions()[target.SessionKey(app.ID, false)]; ok {
			if port == 0 && sess.Port > 0 {
				port = sess.Port
			}
			sessPID = sess.PID
		}
	}

	if port == 0 || (opts.Port > 0 && opts.Port != port) {
		return nil, false
	}

	pid := 0
	if owner := listeningPIDOnPort(port); owner > 0 {
		if idx := indexOfPID(app.Running, owner); idx < 0 || app.Running[idx].Isolated != opts.Isolated {
			return nil, false
		}
		pid = owner
	} else if matched := filterProcsByIsolation(app.Running, opts.Isolated); len(matched) > 0 {
		pid = mainPIDOf(matched)
	} else {
		pid = sessPID
	}

	ver, err := fetchCDPVersion(ctx, port)
	if err != nil {
		return nil, false
	}
	targets, _ := fetchCDPTargets(ctx, port)
	_ = target.SaveSession(target.Session{
		AppID:        app.ID,
		PID:          pid,
		Port:         port,
		BrowserWSURL: ver.WebSocketDebuggerURL,
		ExePath:      app.ExePath,
		UserDataDir:  userDir,
		Isolated:     opts.Isolated,
	})
	return buildAttachResult(app.ID, app.ExePath, pid, port, true, opts.Isolated, userDir, ver, targets), true
}

func buildAttachResult(appID, exePath string, pid, port int, reused, isolated bool, userDataDir string, ver cdpVersionResponse, targets []target.CDPTarget) *target.AttachResult {
	return &target.AttachResult{
		AppID:           appID,
		ExePath:         exePath,
		PID:             pid,
		Port:            port,
		Reused:          reused,
		Isolated:        isolated,
		UserDataDir:     userDataDir,
		Browser:         ver.Browser,
		ProtocolVersion: ver.ProtocolVersion,
		V8Version:       ver.V8Version,
		BrowserWSURL:    ver.WebSocketDebuggerURL,
		Targets:         targets,
	}
}

func filterProcsByIsolation(procs []target.ProcInfo, isolated bool) []target.ProcInfo {
	var out []target.ProcInfo
	for _, p := range procs {
		if p.Isolated == isolated {
			out = append(out, p)
		}
	}
	return out
}

func waitForCDP(ctx context.Context, port int, timeout time.Duration, exitCh <-chan error) (cdpVersionResponse, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(cdpPollInterval)
	defer ticker.Stop()

	for {
		if ver, err := fetchCDPVersion(ctx, port); err == nil {
			return ver, nil
		}
		select {
		case exitErr := <-exitCh:
			// Electron single-instance handoff exits immediately after forwarding argv to the primary PID.
			if ver, err := fetchCDPVersion(ctx, port); err == nil {
				return ver, nil
			}
			if exitErr != nil {
				return cdpVersionResponse{}, fmt.Errorf("process exited early (%v); check single-instance lock", exitErr)
			}
			return cdpVersionResponse{}, fmt.Errorf("process exited immediately (likely forwarded to an existing instance)")
		case <-deadline.C:
			return cdpVersionResponse{}, fmt.Errorf("timed out after %s waiting for /json/version", timeout)
		case <-ctx.Done():
			return cdpVersionResponse{}, ctx.Err()
		case <-ticker.C:
		}
	}
}

func waitForTargets(ctx context.Context, port int, wait time.Duration) []target.CDPTarget {
	deadline := time.Now().Add(wait)
	var latest []target.CDPTarget
	for {
		if targets, err := fetchCDPTargets(ctx, port); err == nil && len(targets) > 0 {
			latest = targets
			for _, t := range targets {
				if t.Type == "page" || t.Type == "webview" {
					return targets
				}
			}
		}
		if time.Now().After(deadline) {
			return latest
		}
		select {
		case <-ctx.Done():
			return latest
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func fetchCDPVersion(ctx context.Context, port int) (cdpVersionResponse, error) {
	var out cdpVersionResponse
	err := fetchCDPJSON(ctx, port, "/json/version", &out)
	return out, err
}

func fetchCDPTargets(ctx context.Context, port int) ([]target.CDPTarget, error) {
	var out []target.CDPTarget
	err := fetchCDPJSON(ctx, port, "/json/list", &out)
	return out, err
}

func fetchCDPJSON(ctx context.Context, port int, path string, dst any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://127.0.0.1:"+strconv.Itoa(port)+path, nil)
	if err != nil {
		return err
	}
	resp, err := cdpHTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("http %d", resp.StatusCode)
	}
	return json.NewDecoder(resp.Body).Decode(dst)
}

func pickPort(requested int) (int, error) {
	if requested > 0 {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(requested))
		if err != nil {
			return 0, fmt.Errorf("requested port %d unavailable: %w", requested, err)
		}
		_ = ln.Close()
		return requested, nil
	}
	for p := 9222; p <= 9299; p++ {
		if ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(p)); err == nil {
			_ = ln.Close()
			return p, nil
		}
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port, nil
}

func mainPIDOf(procs []target.ProcInfo) int {
	for _, p := range procs {
		if p.IsMain {
			return p.PID
		}
	}
	if len(procs) > 0 {
		return procs[0].PID
	}
	return 0
}
