package cdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"slices"
	"syscall"
	"time"

	"voodoo/internal/journal"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

type keeperConfig struct {
	AppID, WSURL, ScriptPath, TabID, URL string
	Isolated, Browser, Managed           bool
	Timeout                              time.Duration
	Intercepts                           []target.Intercept
}

type keeperReply struct {
	Pages []target.InjectedPage
	Error string
}

func (d *Runtime) Inject(ctx context.Context, app target.App, opts target.InjectOptions) (*target.InjectResult, error) {
	start := time.Now()
	if opts.Mode == target.ModeAsar {
		return nil, errors.New("ASAR requires an Electron target")
	}
	path := opts.ScriptPath
	var err error
	if path != "" {
		path, err = filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		if stat, err := os.Stat(path); err != nil || !stat.Mode().IsRegular() {
			return nil, fmt.Errorf("invalid script path %q", path)
		}
	} else if opts.Mod == nil {
		return nil, errors.New("script path is required")
	}
	if err := ValidateURL(opts.Attach.URL); err != nil {
		return nil, err
	}
	browser := app.Kind == target.KindChromium
	if !browser && opts.Attach.URL != "" {
		return nil, errors.New("--url requires Chromium")
	}
	if opts.DryRun {
		if opts.Attach.Port < 0 || opts.Attach.Port > 65535 {
			return nil, errors.New("invalid CDP port")
		}
		if browser && (opts.Attach.Relaunch || app.ActivePort != 0 && (opts.Attach.Isolated || opts.Attach.Port != app.ActivePort)) {
			return nil, errors.New("invalid Chromium attach options")
		}
		return &target.InjectResult{AppID: app.ID, Mode: target.ModeCDP, Isolated: opts.Attach.Isolated || app.RequiresIsolation(), Port: opts.Attach.Port, ScriptPath: path, DryRun: true, ElapsedMs: float64(time.Since(start).Microseconds()) / 1000}, nil
	}
	if opts.Attach.Timeout <= 0 {
		opts.Attach.Timeout = 20 * time.Second
	}
	connect := opts.Attach
	connect.Tab, connect.URL = "", ""
	res, err := d.resolveAttach(ctx, app, connect, false)
	if err != nil {
		return nil, err
	}
	out := &target.InjectResult{AppID: app.ID, Mode: target.ModeCDP, Isolated: res.Isolated, PID: res.PID, Port: res.Port, ScriptPath: path}
	config := keeperConfig{AppID: app.ID, WSURL: res.BrowserWSURL, ScriptPath: path, Isolated: res.Isolated, Browser: browser, URL: opts.Attach.URL, Timeout: opts.Attach.Timeout, Intercepts: opts.Intercepts}
	if browser || opts.Attach.Tab != "" {
		if err := SelectTab(ctx, res, opts.Attach, true); err != nil {
			return nil, err
		}
		config.TabID = res.Targets[0].ID
	}
	if opts.Mod != nil && !opts.Watch {
		return installManaged(ctx, opts, config, out, start)
	}
	sc, err := resolveSidecar(ctx, opts.Sidecar)
	if err != nil {
		return nil, err
	}
	if sc != nil {
		out.SidecarURL = sc.URL
	}
	if _, _, err := notifyKeeper(ctx, target.LoadSessions()[target.SessionKey(app.ID, res.Isolated)]); err != nil {
		return nil, err
	}
	if opts.Watch {
		return nil, config.run(ctx, true)
	}
	out.Pages, err = config.spawn(ctx)
	if err != nil {
		return nil, err
	}
	out.ElapsedMs = float64(time.Since(start).Microseconds()) / 1000
	return out, nil
}

func (d *Runtime) Watch(ctx context.Context, app target.App, opts target.InjectOptions) error {
	opts.Watch = true
	_, err := d.Inject(ctx, app, opts)
	return err
}

func (d *Runtime) resolveAttach(ctx context.Context, app target.App, opts target.AttachOptions, inspect bool) (*target.AttachResult, error) {
	if app.Kind == target.KindChromium || app.RequiresIsolation() || opts.Isolated || opts.Relaunch || opts.Port != 0 {
		return d.Connect(ctx, app, opts)
	}
	hasMain := slices.ContainsFunc(app.Running, func(p target.ProcInfo) bool { return !p.Isolated })
	if inspect && hasMain {
		if res, ok := Reuse(ctx, app, opts); ok {
			return res, nil
		}
	}
	if inspect || !hasMain {
		if res, ok := Reuse(ctx, app, target.AttachOptions{Isolated: true}); ok {
			return res, nil
		}
	}
	return d.Connect(ctx, app, opts)
}

func UndoLive(ctx context.Context, app target.App, opts target.UndoOptions) (*target.UndoResult, bool, error) {
	isolated := opts.Isolated || app.RequiresIsolation()
	sessions := target.LoadSessions()
	if !isolated && app.ActivePort == 0 {
		_, main := sessions[target.SessionKey(app.ID, false)]
		_, iso := sessions[target.SessionKey(app.ID, true)]
		isolated = !main && iso
	}
	out := &target.UndoResult{AppID: app.ID, Isolated: isolated}
	prev := sessions[target.SessionKey(app.ID, isolated)]
	pages, ok, err := notifyKeeper(ctx, prev)
	if err != nil {
		return nil, false, err
	}
	// Graph watches, branches and native resources can outlive the last
	// package, or be created without a page-script keeper at all.
	if !prev.Managed && prev.AppID != "" {
		n, released, err := stopManaged(ctx, prev)
		if err != nil {
			return nil, false, err
		}
		pages = max(pages, n)
		ok = ok || released
	}
	if !ok && (app.Kind != target.KindChromium || prev.TabID != "") {
		if res, reused := Reuse(ctx, app, target.AttachOptions{Isolated: isolated}); reused {
			pages, err = directCDPTeardown(ctx, res, prev.TabID, prev.KeeperClaim)
			if err != nil {
				return nil, false, err
			}
		}
	}
	out.CDPRestoredPages = pages
	if ok || pages > 0 {
		_ = target.DeleteAppliedMod(app.ID, isolated)
	}
	return out, ok, nil
}

// The child owns Fetch from its first navigation until rollback. Its pipes carry
// the rules and a single readiness reply, never a token on the command line.
func (k keeperConfig) spawn(ctx context.Context) ([]target.InjectedPage, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	data, err := json.Marshal(k)
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(exe, "_keep")
	configureKeeper(cmd)
	cmd.Stdin = bytes.NewReader(data)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	defer stdout.Close()
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, k.Timeout+5*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	var ready keeperReply
	err = json.NewDecoder(stdout).Decode(&ready)
	if !stop() || err != nil || ready.Error != "" {
		if err != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
		if ready.Error != "" {
			return nil, errors.New(ready.Error)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("keeper startup: %w", err)
	}
	// Wait reaps the helper when the parent is a long-lived MCP server.
	go cmd.Wait()
	return ready.Pages, nil
}

func RunKeeper() error {
	var k keeperConfig
	if err := json.NewDecoder(io.LimitReader(os.Stdin, 16<<20)).Decode(&k); err != nil {
		return err
	}
	_ = os.Stdin.Close()
	err := k.run(context.Background(), false)
	if err != nil {
		_ = json.NewEncoder(os.Stdout).Encode(keeperReply{Error: err.Error()})
	}
	return err
}

func (k keeperConfig) run(ctx context.Context, watch bool) (exitErr error) {
	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	data, err := readScriptWithRetry(k.ScriptPath)
	if err != nil {
		return err
	}
	wal := journal.Default()
	processID, err := wal.TrackSelf(ctx, "keeper")
	if err != nil {
		return err
	}
	defer func() { exitErr = errors.Join(exitErr, wal.Release(context.Background(), processID)) }()
	session := target.LoadSessions()[target.SessionKey(k.AppID, k.Isolated)]
	if session.BrowserWSURL != k.WSURL {
		return errors.New("keeper target session changed")
	}
	pageID, err := ClaimPage(ctx, session, k.TabID, "mods", "")
	if err != nil {
		return err
	}
	var uncertain bool
	defer func() { exitErr = errors.Join(exitErr, finishClaim(pageID, uncertain)) }()
	sc, _ := sidecar.Active(ctx)
	cfg := bundleConfig{Owner: pageID, App: k.AppID, Browser: k.Browser, Tab: k.TabID}
	if !k.Browser {
		cfg.Sidecar = bundleSidecarFromInfo(sc)
	}
	curRev := SHA256(data)
	bundle := buildBundle(filepath.Base(k.ScriptPath), string(data), curRev, cfg)
	setup, cancel := context.WithTimeout(sigCtx, k.Timeout)
	defer cancel()
	ls, err := startLiveSession(setup, k, bundle, sc)
	if err != nil {
		return err
	}
	ls.owner = pageID
	defer func() {
		_ = ls.Close()
		uncertain = uncertain || ls.partial.Load()
	}()
	addr, token, closeSrv, stopCh, controlled, err := startKeeperServer(ls)
	if err != nil {
		return err
	}
	defer closeSrv()
	owner := target.Session{AppID: k.AppID, Isolated: k.Isolated, BrowserWSURL: k.WSURL, KeeperPID: os.Getpid(), KeeperClaim: pageID, KeeperAddr: addr, KeeperToken: token, ScriptPath: k.ScriptPath, TabID: k.TabID}
	if err := owner.RegisterKeeper(); err != nil {
		if os.IsExist(err) {
			return fmt.Errorf("another mod operation is in progress for %s", k.AppID)
		}
		return fmt.Errorf("register keeper for %s: %w", k.AppID, err)
	}
	defer owner.ClearKeeper()
	pages, err := ls.discoverPages(setup)
	cancel()
	if err != nil {
		ls.finish(true)
		return err
	}
	ClearStaleAppliedMod(k.AppID, k.Isolated, k.ScriptPath)
	ls.ready.Store(true)
	var ticks <-chan time.Time
	var stat os.FileInfo
	if watch {
		fmt.Printf("injected %s into %d page(s)\n", k.ScriptPath, len(pages))
		stat, _ = os.Stat(k.ScriptPath)
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		ticks = ticker.C
	} else {
		if err := json.NewEncoder(os.Stdout).Encode(keeperReply{Pages: pages}); err != nil {
			ls.finish(true)
			return err
		}
		_ = os.Stdout.Close()
	}
	for {
		select {
		case <-ls.ctx.Done():
			if controlled.Load() {
				<-stopCh
			} else {
				uncertain = true
			}
			return nil
		case <-stopCh:
			return nil
		case <-sigCtx.Done():
			if !controlled.CompareAndSwap(false, true) {
				<-stopCh
				return nil
			}
			closeSrv()
			detach := watch && ctx.Err() == nil && len(k.Intercepts) == 0
			ls.finish(!detach)
			if detach {
				k.URL = ""
				owner.ClearKeeper()
				if _, err := k.spawn(ctx); err != nil {
					uncertain = true
					return err
				}
				fmt.Fprintln(os.Stderr, "watcher detached; use voodoo undo to remove the active mod")
			}
			return ctx.Err()
		case <-ticks:
			st, err := os.Stat(k.ScriptPath)
			if err != nil || (stat != nil && st.ModTime().Equal(stat.ModTime()) && st.Size() == stat.Size()) {
				continue
			}
			data, err := readScriptWithRetry(k.ScriptPath)
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			stat = st
			rev := SHA256(data)
			if rev == curRev {
				continue
			}
			reload, cancel := context.WithTimeout(ctx, 5*time.Second)
			n, err := ls.Reload(reload, buildBundle(filepath.Base(k.ScriptPath), string(data), rev, cfg))
			cancel()
			if err != nil {
				fmt.Fprintln(os.Stderr, err)
				continue
			}
			curRev = rev
			fmt.Printf("reloaded %s on %d page(s)\n", k.ScriptPath, n)
		}
	}
}

var keeperHTTP = &http.Client{Timeout: 4 * time.Second, CheckRedirect: noRedirect}
