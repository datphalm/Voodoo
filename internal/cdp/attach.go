package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/target"
)

const cdpPollInterval = 80 * time.Millisecond

var cdpHTTP = &http.Client{Timeout: 600 * time.Millisecond, CheckRedirect: noRedirect}

type cdpVersionResponse struct {
	Browser              string `json:"Browser"`
	ProtocolVersion      string `json:"Protocol-Version"`
	V8Version            string `json:"V8-Version"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

type Runtime struct {
	Connect func(context.Context, target.App, target.AttachOptions) (*target.AttachResult, error)
}

func ListenerPID(port int) int { return Listeners()[port] }

func Launch(ctx context.Context, app target.App, opts target.AttachOptions, userDataDir string, args, extraEnv []string) (*target.AttachResult, error) {
	return launch(ctx, app, opts, userDataDir, args, extraEnv, false)
}

// LaunchBrowser keeps the original child handle until the requested tab has
// been selected. A startup failure must neither publish a stale session nor
// require looking up a process by a potentially recycled PID.
func LaunchBrowser(ctx context.Context, app target.App, opts target.AttachOptions, userDataDir string, args []string) (*target.AttachResult, error) {
	if app.Kind != target.KindChromium || !opts.Isolated {
		return nil, errors.New("browser launch requires an isolated Chromium profile")
	}
	return launch(ctx, app, opts, userDataDir, args, nil, true)
}

func launch(ctx context.Context, app target.App, opts target.AttachOptions, userDataDir string, args, extraEnv []string, selectTab bool) (*target.AttachResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for _, arg := range opts.ExtraArgs {
		key, _, _ := strings.Cut(strings.TrimLeft(strings.ToLower(strings.TrimSpace(arg)), "-/"), "=")
		switch key {
		case "user-data-dir", "profile-directory", "remote-debugging-address", "remote-debugging-port", "remote-allow-origins", "remote-debugging-pipe":
			return nil, fmt.Errorf("reserved launch option %q", key)
		}
	}
	if opts.Isolated && (app.Kind == target.KindChromium || app.Kind == target.KindElectron) {
		if err := checkProfile(app.ID, userDataDir, true); err != nil {
			return nil, err
		}
	}
	port, err := pickPort(opts.Port)
	if err != nil {
		return nil, err
	}

	args = append(args,
		"--remote-debugging-port="+strconv.Itoa(port),
		"--remote-debugging-address=127.0.0.1",
	)

	args = append(args, opts.ExtraArgs...)

	child, exitCh, err := spawn(app.ExePath, args, extraEnv)
	if err != nil {
		return nil, fmt.Errorf("launch %s: %w", app.ExePath, err)
	}

	pid := child.Pid
	attachedOK := false
	defer func() {
		// The retained process handle cannot be redirected by PID reuse or
		// single-instance handoff. Never terminate the listener by port.
		if opts.Isolated && !attachedOK {
			_ = child.Kill()
			<-exitCh
		}
	}()
	ver, err := waitForCDP(ctx, port, opts.Timeout, exitCh)
	if err != nil {
		return nil, fmt.Errorf("%s (pid %d) CDP attach failed on 127.0.0.1:%d: %w", app.ID, pid, port, err)
	}

	targets := waitForTargets(ctx, port, 1500*time.Millisecond)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	owner := ListenerPID(port)
	if owner != pid && (app.Kind == target.KindChromium || owner <= 0 || !opts.Isolated || !samePath(FlagValue(CommandLine(owner), "--user-data-dir="), userDataDir)) {
		return nil, fmt.Errorf("CDP listener on %d does not belong to launched %s", port, app.ID)
	}
	if selectTab && (opts.URL != "" || opts.Tab != "") {
		candidate := target.AttachResult{AppID: app.ID, Isolated: opts.Isolated, BrowserWSURL: ver.WebSocketDebuggerURL, Targets: targets}
		if err := SelectTab(ctx, &candidate, opts, false); err != nil {
			return nil, fmt.Errorf("select initial tab: %w", err)
		}
		targets = candidate.Targets
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result, err := attached(app, owner, port, false, opts.Isolated, userDataDir, ver, targets)
	attachedOK = err == nil
	return result, err
}

func Reuse(ctx context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, bool) {
	port, userDir := app.ActivePort, app.UserDataDir
	if opts.Isolated {
		port, userDir = 0, ProfileDir(app.ID)
		if err := checkProfile(app.ID, userDir, false); err != nil {
			return nil, false
		}
		for _, p := range app.Running {
			if p.Isolated && p.IsMain && p.CDPPort > 0 && (opts.Port == 0 || p.CDPPort == opts.Port) {
				port = p.CDPPort
				break
			}
		}
	}
	if port == 0 {
		sess := target.LoadSessions()[target.SessionKey(app.ID, opts.Isolated)]
		if samePath(sess.ExePath, app.ExePath) && samePath(sess.UserDataDir, userDir) {
			port = sess.Port
		}
	}
	if port == 0 || (opts.Port > 0 && opts.Port != port) {
		return nil, false
	}

	pid := ListenerPID(port)
	if idx := IndexOfPID(app.Running, pid); pid <= 0 || idx < 0 || app.Running[idx].Isolated != opts.Isolated {
		return nil, false
	}

	ver, err := fetchCDPVersion(ctx, port)
	// Electron can stall the first version probe while the splash screen closes.
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil && pid > 0 && ListenerPID(port) == pid {
		ver, err = fetchCDPVersion(ctx, port)
	}
	if err != nil {
		return nil, false
	}
	targets, _ := fetchCDPTargets(ctx, port)
	res, err := attached(app, pid, port, true, opts.Isolated, userDir, ver, targets)
	return res, err == nil
}

func attached(app target.App, pid, port int, reused, isolated bool, userDataDir string, ver cdpVersionResponse, targets []target.CDPTarget) (*target.AttachResult, error) {
	session := target.Session{AppID: app.ID, PID: pid, Port: port, BrowserWSURL: ver.WebSocketDebuggerURL, ExePath: app.ExePath, UserDataDir: userDataDir, Isolated: isolated}
	if err := target.SaveSession(session); err != nil {
		return nil, fmt.Errorf("save CDP session: %w", err)
	}
	return &target.AttachResult{
		AppID:           app.ID,
		ExePath:         app.ExePath,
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
	}, nil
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
	if err := fetchCDPJSON(ctx, port, "/json/version", &out); err != nil {
		return out, err
	}
	u, err := url.Parse(out.WebSocketDebuggerURL)
	if err != nil || u.Scheme != "ws" || u.Host != "127.0.0.1:"+strconv.Itoa(port) || u.User != nil {
		return out, fmt.Errorf("invalid loopback browser WebSocket on port %d", port)
	}
	return out, nil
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
	return json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(dst)
}

func pickPort(requested int) (int, error) {
	if requested < 0 || requested > 65535 {
		return 0, fmt.Errorf("invalid port %d", requested)
	}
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

func ProfileDir(appID string) string {
	return filepath.Join(target.DataDir(), "profiles", appID)
}

func samePath(a, b string) bool {
	if a == "" || b == "" {
		return a == b
	}
	a, b = filepath.Clean(a), filepath.Clean(b)
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

// checkProfile checks each component before creating the next. Isolated
// profiles are reusable application data and must never follow links into
// another profile or be deleted wholesale on undo.
func checkProfile(appID, dir string, create bool) error {
	if !filepath.IsLocal(appID) || strings.ContainsAny(appID, ":/\\\x00") ||
		strings.TrimRight(appID, ". ") != appID || !filepath.IsAbs(dir) ||
		dir != filepath.Clean(dir) || !samePath(dir, ProfileDir(appID)) {
		return errors.New("invalid isolated profile path")
	}
	for _, path := range []string{target.DataDir(), filepath.Dir(dir), dir} {
		if create {
			if err := os.MkdirAll(path, 0700); err != nil {
				return err
			}
		}
		st, err := os.Lstat(path)
		if err != nil {
			return err
		}
		if !st.IsDir() || !privateProfileDir(st) {
			return errors.New("isolated profile requires an owned directory without links")
		}
	}
	return nil
}

func IndexOfPID(procs []target.ProcInfo, pid int) int {
	for i, p := range procs {
		if p.PID == pid {
			return i
		}
	}
	return -1
}

func FlagValue(cmdLine, prefix string) string {
	var found string
	seen := false
	for len(cmdLine) > 0 {
		cmdLine = strings.TrimLeft(cmdLine, " \t\r\n")
		if cmdLine == "" {
			break
		}
		inQuotes := false
		end := 0
		for ; end < len(cmdLine); end++ {
			ch := cmdLine[end]
			if ch == '"' && (end == 0 || cmdLine[end-1] != '\\') {
				inQuotes = !inQuotes
			}
			if !inQuotes && (ch == ' ' || ch == '\t' || ch == '\r' || ch == '\n') {
				break
			}
		}
		arg := strings.Trim(cmdLine[:end], "\"")
		if arg == "--" {
			break
		}
		if inQuotes {
			return ""
		}
		if value, ok := strings.CutPrefix(arg, prefix); ok {
			if seen {
				return ""
			}
			seen = true
			found = strings.Trim(value, "\"")
		}
		cmdLine = cmdLine[end:]
	}
	return found
}

func ActivePort(userDataDir string) int {
	if userDataDir == "" {
		return 0
	}
	path := filepath.Join(userDataDir, "DevToolsActivePort")
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
		return 0
	}
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, 4097))
	if err != nil || len(raw) > 4096 {
		return 0
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

func Alive(port int) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	_, err := fetchCDPVersion(ctx, port)
	return err == nil
}

func noRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func Spawn(exe string, args, extraEnv []string) (int, <-chan error, error) {
	child, exit, err := spawn(exe, args, extraEnv)
	if err != nil {
		return 0, nil, err
	}
	return child.Pid, exit, nil
}

func spawn(exe string, args, extraEnv []string) (*os.Process, <-chan error, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}
	configureLaunch(cmd)
	if err := cmd.Start(); err != nil {
		return nil, nil, err
	}
	exit := make(chan error, 1)
	go func() {
		exit <- cmd.Wait()
		close(exit)
	}()
	return cmd.Process, exit, nil
}
