package electron

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

//go:embed payload.js
var payloadJS string

var keeperHTTP = &http.Client{Timeout: 500 * time.Millisecond}

const teardownExpr = `(function () {
  var count = 0;
  if (window.__voodoo && typeof window.__voodoo.teardown === "function") {
    window.__voodoo.teardown();
    count++;
  }
  document.querySelectorAll("[data-voodoo]").forEach(function (el) { el.remove(); count++; });
  return count;
})()`

type attachedPage struct {
	TargetID  string
	SessionID string
	Title     string
	URL       string
	ScriptID  string
}

type liveSession struct {
	client *CDPClient
	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	bundle    string
	pages     map[string]*attachedPage
	attaching map[string]bool
	closed    bool
	firstErr  error

	readyCh chan struct{}
	wg      sync.WaitGroup
}

func (d *Driver) Inject(ctx context.Context, app target.App, opts target.InjectOptions) (*target.InjectResult, error) {
	if opts.ScriptPath == "" {
		return nil, errors.New("script path is required")
	}
	absScript, err := filepath.Abs(opts.ScriptPath)
	if err != nil {
		return nil, err
	}
	scriptBytes, err := readScriptWithRetry(absScript)
	if err != nil {
		return nil, err
	}

	if opts.Mode == target.ModeAsar {
		return d.injectAsar(ctx, app, absScript, scriptBytes, opts)
	}
	if opts.Watch {
		return nil, d.Watch(ctx, app, opts)
	}

	start := time.Now()
	_, _ = notifyKeeper(app.ID, opts.Attach.Isolated, "replace")

	res, err := d.resolveLiveAttach(ctx, app, opts.Attach)
	if err != nil {
		return nil, err
	}
	timeout := opts.Attach.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	if opts.DryRun {
		drySc := ""
		if info, _ := sidecar.Active(ctx); info != nil {
			drySc = info.URL
		}
		return &target.InjectResult{
			AppID:      app.ID,
			Mode:       target.ModeCDP,
			Isolated:   res.Isolated,
			PID:        res.PID,
			Port:       res.Port,
			SidecarURL: drySc,
			ScriptPath: absScript,
			ElapsedMs:  float64(time.Since(start).Microseconds()) / 1000.0,
			DryRun:     true,
		}, nil
	}

	scInfo, err := resolveSidecar(ctx, opts.Sidecar)
	if err != nil {
		return nil, err
	}
	clearStaleAppliedMod(app.ID, res.Isolated, absScript)
	bundle := buildBundle(filepath.Base(absScript), string(scriptBytes), sha256Hex(scriptBytes), bundleConfig{
		App:     app.ID,
		Sidecar: bundleSidecarFromInfo(scInfo),
	})
	ls, err := startLiveSession(ctx, res.BrowserWSURL, bundle)
	if err != nil {
		return nil, err
	}

	pages, err := ls.WaitPages(ctx, timeout)
	if err != nil {
		_ = ls.Close()
		return nil, err
	}

	// Hand off persistent BypassCSP + addScriptToEvaluateOnNewDocument to detached _keep.
	relCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	ls.ReleasePersistence(relCtx)
	cancel()

	if err := spawnKeeperAndWait(app.ID, res.BrowserWSURL, absScript, res.Isolated); err != nil {
		fmt.Fprintf(os.Stderr, "voodoo: warning: persistence keeper failed to start (%v)\n", err)
	}

	sidecarURL := ""
	if scInfo != nil {
		sidecarURL = scInfo.URL
	}
	return &target.InjectResult{
		AppID:      app.ID,
		Mode:       target.ModeCDP,
		Isolated:   res.Isolated,
		PID:        res.PID,
		Port:       res.Port,
		SidecarURL: sidecarURL,
		ScriptPath: absScript,
		ElapsedMs:  float64(time.Since(start).Microseconds()) / 1000.0,
		Pages:      pages,
	}, nil
}

func (d *Driver) Watch(ctx context.Context, app target.App, opts target.InjectOptions) error {
	if opts.Mode == target.ModeAsar {
		return errors.New("--watch is only supported in live CDP mode, not --asar")
	}
	absScript, err := filepath.Abs(opts.ScriptPath)
	if err != nil {
		return err
	}
	scriptBytes, err := readScriptWithRetry(absScript)
	if err != nil {
		return err
	}

	_, _ = notifyKeeper(app.ID, opts.Attach.Isolated, "replace")

	res, err := d.resolveLiveAttach(ctx, app, opts.Attach)
	if err != nil {
		return err
	}
	timeout := opts.Attach.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	curRev := sha256Hex(scriptBytes)
	scInfo, err := resolveSidecar(ctx, opts.Sidecar)
	if err != nil {
		return err
	}
	clearStaleAppliedMod(app.ID, res.Isolated, absScript)
	bundle := buildBundle(filepath.Base(absScript), string(scriptBytes), curRev, bundleConfig{
		App:     app.ID,
		Sidecar: bundleSidecarFromInfo(scInfo),
	})

	t0 := time.Now()
	ls, err := startLiveSession(ctx, res.BrowserWSURL, bundle)
	if err != nil {
		return err
	}
	pages, err := ls.WaitPages(ctx, timeout)
	if err != nil {
		_ = ls.Close()
		return err
	}
	fmt.Printf("[%s] injected %s -> %d page(s) (%.1fms)\n",
		time.Now().Format("15:04:05"), filepath.Base(absScript), len(pages), float64(time.Since(t0).Microseconds())/1000.0)

	closeSrv, stopCh, controlled, pid, err := bindSessionKeeper(app.ID, res.Isolated, absScript, ls)
	if err != nil {
		_ = ls.Close()
		return err
	}
	defer closeSrv()

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	lastStat, _ := os.Stat(absScript)
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			clearKeeperIfOwner(app.ID, res.Isolated, pid)
			_ = ls.Close()
			return ctx.Err()
		case <-ls.Done():
			if controlled.Load() {
				<-stopCh
				return nil
			}
			clearKeeperIfOwner(app.ID, res.Isolated, pid)
			fmt.Fprintf(os.Stderr, "[%s] target %s closed CDP session\n", time.Now().Format("15:04:05"), app.ID)
			return nil
		case <-stopCh:
			return nil
		case <-sigCh:
			closeSrv()
			clearKeeperIfOwner(app.ID, res.Isolated, pid)
			relCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			ls.ReleasePersistence(relCtx)
			cancel()
			if err := spawnKeeperAndWait(app.ID, res.BrowserWSURL, absScript, res.Isolated); err != nil {
				fmt.Fprintf(os.Stderr, "\nwatcher stopped; keeper handoff failed (%v)\n", err)
				return nil
			}
			undoHint := app.ID
			if res.Isolated {
				undoHint += " --isolated"
			}
			fmt.Fprintf(os.Stderr, "\nwatcher detached; mod remains active in %s — run 'voodoo undo %s' to remove\n", app.ID, undoHint)
			return nil
		case <-ticker.C:
			st, err := os.Stat(absScript)
			if err != nil || (lastStat != nil && st.ModTime().Equal(lastStat.ModTime()) && st.Size() == lastStat.Size()) {
				continue
			}
			lastStat = st
			// Debounce editor atomic write/rename bursts before reading.
			time.Sleep(25 * time.Millisecond)
			data, err := readScriptWithRetry(absScript)
			if err != nil {
				fmt.Fprintf(os.Stderr, "[%s] read error: %v\n", time.Now().Format("15:04:05"), err)
				continue
			}
			newRev := sha256Hex(data)
			if newRev == curRev {
				continue
			}
			reloadSc, _ := resolveSidecar(ctx, opts.Sidecar)
			newBundle := buildBundle(filepath.Base(absScript), string(data), newRev, bundleConfig{
				App:     app.ID,
				Sidecar: bundleSidecarFromInfo(reloadSc),
			})
			reloadStart := time.Now()
			reloadCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
			n, reloadErr := ls.Reload(reloadCtx, newBundle)
			cancel()
			curRev = newRev
			ms := float64(time.Since(reloadStart).Microseconds()) / 1000.0
			if reloadErr != nil {
				fmt.Fprintf(os.Stderr, "[%s] error in %s (%.1fms): %v\n",
					time.Now().Format("15:04:05"), filepath.Base(absScript), ms, reloadErr)
				continue
			}
			fmt.Printf("[%s] reloaded %s -> %d page(s) (%.1fms)\n",
				time.Now().Format("15:04:05"), filepath.Base(absScript), n, ms)
		}
	}
}

// RunKeeper holds CDP BypassCSP and addScriptToEvaluateOnNewDocument open for one-shot injects.
func RunKeeper(appID, wsURL, scriptPath string, isolated bool) error {
	data, err := readScriptWithRetry(scriptPath)
	if err != nil {
		return err
	}
	scInfo, _ := sidecar.Active(context.Background())
	bundle := buildBundle(filepath.Base(scriptPath), string(data), sha256Hex(data), bundleConfig{
		App:     appID,
		Sidecar: bundleSidecarFromInfo(scInfo),
	})

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	ls, err := startLiveSession(ctx, wsURL, bundle)
	if err != nil {
		return err
	}

	closeSrv, stopCh, controlled, pid, err := bindSessionKeeper(appID, isolated, scriptPath, ls)
	if err != nil {
		_ = ls.Close()
		return err
	}
	defer closeSrv()

	_, _ = ls.WaitPages(ctx, 10*time.Second)

	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	select {
	case <-ls.Done():
		if controlled.Load() {
			<-stopCh
			return nil
		}
		clearKeeperIfOwner(appID, isolated, pid)
	case <-stopCh:
	case <-sigCh:
		clearKeeperIfOwner(appID, isolated, pid)
		c, cCancel := context.WithTimeout(context.Background(), 2*time.Second)
		ls.ReleasePersistence(c)
		cCancel()
	}
	return nil
}

func bindSessionKeeper(appID string, isolated bool, scriptPath string, ls *liveSession) (func(), <-chan struct{}, *atomic.Bool, int, error) {
	addr, token, closeSrv, stopCh, controlled, err := startKeeperServer(
		func() int {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return ls.ReleasePersistence(c)
		},
		func() int {
			c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			return ls.TeardownAll(c)
		},
	)
	if err != nil {
		return nil, nil, nil, 0, err
	}
	pid := os.Getpid()
	_ = target.UpdateSessionKeeper(appID, isolated, pid, addr, token, scriptPath)
	return closeSrv, stopCh, controlled, pid, nil
}

func (d *Driver) resolveLiveAttach(ctx context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 20 * time.Second
	}
	if !opts.Isolated && !opts.Relaunch && opts.Port == 0 && len(filterProcsByIsolation(app.Running, false)) == 0 {
		if res, ok := tryReuseSession(ctx, app, target.AttachOptions{Isolated: true, Timeout: opts.Timeout}); ok {
			return ensureBrowserWS(ctx, res)
		}
	}
	res, err := d.Attach(ctx, app, opts)
	if err != nil {
		if app.AsarPath != "" && app.Fuses.AsarIntegrity != target.FuseEnabled && !opts.Relaunch && !opts.Isolated {
			return nil, fmt.Errorf("%w (or use --asar for offline patch)", err)
		}
		return nil, err
	}
	return ensureBrowserWS(ctx, res)
}

func (d *Driver) resolveInspectAttach(ctx context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, error) {
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}
	if !opts.Isolated && !opts.Relaunch && opts.Port == 0 {
		if res, ok := tryReuseSession(ctx, app, opts); ok {
			return ensureBrowserWS(ctx, res)
		}
		if res, ok := tryReuseSession(ctx, app, target.AttachOptions{Isolated: true, Timeout: opts.Timeout}); ok {
			return ensureBrowserWS(ctx, res)
		}
	}
	return d.resolveLiveAttach(ctx, app, opts)
}

func ensureBrowserWS(ctx context.Context, res *target.AttachResult) (*target.AttachResult, error) {
	if res.BrowserWSURL == "" {
		ver, err := fetchCDPVersion(ctx, res.Port)
		if err != nil || ver.WebSocketDebuggerURL == "" {
			return nil, fmt.Errorf("missing browser WebSocket debugger URL on 127.0.0.1:%d", res.Port)
		}
		res.BrowserWSURL = ver.WebSocketDebuggerURL
	}
	return res, nil
}

func startLiveSession(ctx context.Context, wsURL, bundle string) (*liveSession, error) {
	client, err := DialCDP(ctx, wsURL)
	if err != nil {
		return nil, err
	}
	sessCtx, cancel := context.WithCancel(context.Background())
	ls := &liveSession{
		client:    client,
		ctx:       sessCtx,
		cancel:    cancel,
		bundle:    bundle,
		pages:     make(map[string]*attachedPage),
		attaching: make(map[string]bool),
		readyCh:   make(chan struct{}, 1),
	}

	ls.wg.Add(1)
	go ls.eventLoop()

	if err := client.Call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		_ = ls.Close()
		return nil, err
	}

	var targetsResp struct {
		TargetInfos []cdpTargetInfo `json:"targetInfos"`
	}
	if err := client.Call(ctx, "", "Target.getTargets", nil, &targetsResp); err == nil {
		for _, t := range targetsResp.TargetInfos {
			ls.considerTarget(t.asTarget())
		}
	}
	return ls, nil
}

func (ls *liveSession) Done() <-chan struct{} {
	return ls.client.Done()
}

func (ls *liveSession) Close() error {
	ls.mu.Lock()
	ls.closed = true
	ls.mu.Unlock()
	ls.cancel()
	err := ls.client.Close()
	ls.wg.Wait()
	return err
}

func (ls *liveSession) WaitPages(ctx context.Context, timeout time.Duration) ([]target.InjectedPage, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()

	for {
		ls.mu.Lock()
		n := len(ls.pages)
		firstErr := ls.firstErr
		attachingCount := len(ls.attaching)
		ls.mu.Unlock()

		if n > 0 && attachingCount == 0 {
			return ls.snapshotPages(), nil
		}
		if firstErr != nil && n == 0 && attachingCount == 0 {
			return nil, firstErr
		}

		select {
		case <-ls.readyCh:
		case <-ls.client.Done():
			return nil, errors.New("browser CDP WebSocket closed while waiting for page target")
		case <-deadline.C:
			if n > 0 {
				return ls.snapshotPages(), nil
			}
			if firstErr != nil {
				return nil, firstErr
			}
			return nil, fmt.Errorf("timed out after %s waiting for an eligible app page target", timeout)
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

func (ls *liveSession) clonePages() []*attachedPage {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	pages := make([]*attachedPage, 0, len(ls.pages))
	for _, p := range ls.pages {
		pages = append(pages, p)
	}
	return pages
}

func (ls *liveSession) snapshotPages() []target.InjectedPage {
	pages := ls.clonePages()
	out := make([]target.InjectedPage, len(pages))
	for i, p := range pages {
		out[i] = target.InjectedPage{
			TargetID: p.TargetID,
			Title:    p.Title,
			URL:      p.URL,
			ScriptID: p.ScriptID,
		}
	}
	return out
}

func (ls *liveSession) addDocScript(ctx context.Context, sessionID, source string) (string, error) {
	var resp struct {
		Identifier string `json:"identifier"`
	}
	err := ls.client.Call(ctx, sessionID, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": source}, &resp)
	return resp.Identifier, err
}

func (ls *liveSession) removeDocScript(ctx context.Context, sessionID, scriptID string) {
	if scriptID != "" {
		_ = ls.client.Call(ctx, sessionID, "Page.removeScriptToEvaluateOnNewDocument", map[string]any{"identifier": scriptID}, nil)
	}
}

func (ls *liveSession) Reload(ctx context.Context, newBundle string) (int, error) {
	ls.mu.Lock()
	ls.bundle = newBundle
	ls.mu.Unlock()

	var firstErr error
	okCount := 0
	for _, p := range ls.clonePages() {
		ls.removeDocScript(ctx, p.SessionID, p.ScriptID)
		scriptID, err := ls.addDocScript(ctx, p.SessionID, newBundle)
		if err != nil && firstErr == nil {
			firstErr = err
		}
		if scriptID != "" {
			ls.mu.Lock()
			if cur, exists := ls.pages[p.TargetID]; exists {
				cur.ScriptID = scriptID
			}
			ls.mu.Unlock()
		}
		if err := evalBundledMod(ctx, ls.client, p.SessionID, newBundle); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		okCount++
	}
	return okCount, firstErr
}

// ReleasePersistence removes addScriptToEvaluateOnNewDocument hooks without tearing down active DOM state.
func (ls *liveSession) ReleasePersistence(ctx context.Context) int {
	pages := ls.clonePages()
	for _, p := range pages {
		ls.removeDocScript(ctx, p.SessionID, p.ScriptID)
	}
	_ = ls.Close()
	return len(pages)
}

func (ls *liveSession) TeardownAll(ctx context.Context) int {
	restored := 0
	for _, p := range ls.clonePages() {
		ls.removeDocScript(ctx, p.SessionID, p.ScriptID)
		_ = ls.client.Call(ctx, p.SessionID, "Page.setBypassCSP", map[string]any{"enabled": false}, nil)
		if evalScript(ctx, ls.client, p.SessionID, teardownExpr, nil) == nil {
			restored++
		}
		_ = ls.client.Call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": p.SessionID}, nil)
	}
	_ = ls.Close()
	return restored
}

func (ls *liveSession) eventLoop() {
	defer ls.wg.Done()
	for {
		select {
		case <-ls.ctx.Done():
			return
		case <-ls.client.Done():
			return
		case ev := <-ls.client.Events():
			switch ev.Method {
			case "Target.targetCreated", "Target.targetInfoChanged":
				var p struct {
					TargetInfo cdpTargetInfo `json:"targetInfo"`
				}
				if json.Unmarshal(ev.Params, &p) == nil {
					ls.considerTarget(p.TargetInfo.asTarget())
				}
			case "Target.targetDestroyed":
				var p struct {
					TargetID string `json:"targetId"`
				}
				if json.Unmarshal(ev.Params, &p) == nil && p.TargetID != "" {
					ls.mu.Lock()
					delete(ls.pages, p.TargetID)
					ls.mu.Unlock()
				}
			case "Target.detachedFromTarget":
				var p struct {
					TargetID  string `json:"targetId"`
					SessionID string `json:"sessionId"`
				}
				if json.Unmarshal(ev.Params, &p) == nil {
					ls.mu.Lock()
					if p.TargetID != "" {
						delete(ls.pages, p.TargetID)
					} else {
						for id, pg := range ls.pages {
							if pg.SessionID == p.SessionID {
								delete(ls.pages, id)
							}
						}
					}
					ls.mu.Unlock()
				}
			}
		}
	}
}

func (ls *liveSession) considerTarget(info target.CDPTarget) {
	if !isEligiblePageTarget(info) {
		return
	}
	ls.mu.Lock()
	if ls.closed {
		ls.mu.Unlock()
		return
	}
	if p, ok := ls.pages[info.ID]; ok {
		p.Title = info.Title
		p.URL = info.URL
		ls.mu.Unlock()
		return
	}
	if ls.attaching[info.ID] {
		ls.mu.Unlock()
		return
	}
	ls.attaching[info.ID] = true
	bundle := ls.bundle
	ls.mu.Unlock()

	ls.wg.Add(1)
	go func() {
		defer ls.wg.Done()
		ls.attachTarget(info, bundle)
	}()
}

func (ls *liveSession) attachTarget(info target.CDPTarget, bundle string) {
	defer func() {
		ls.mu.Lock()
		delete(ls.attaching, info.ID)
		ls.mu.Unlock()
		ls.signalReady()
	}()

	callCtx, cancel := context.WithTimeout(ls.ctx, 8*time.Second)
	defer cancel()

	var attachResp struct {
		SessionID string `json:"sessionId"`
	}
	if err := ls.client.Call(callCtx, "", "Target.attachToTarget", map[string]any{
		"targetId": info.ID,
		"flatten":  true,
	}, &attachResp); err != nil {
		return
	}
	sid := attachResp.SessionID

	if err := ls.client.Call(callCtx, sid, "Page.enable", nil, nil); err != nil {
		_ = ls.client.Call(callCtx, "", "Target.detachFromTarget", map[string]any{"sessionId": sid}, nil)
		return
	}
	_ = ls.client.Call(callCtx, sid, "Page.setBypassCSP", map[string]any{"enabled": true}, nil)

	scriptID, err := ls.addDocScript(callCtx, sid, bundle)
	if err != nil {
		_ = ls.client.Call(callCtx, "", "Target.detachFromTarget", map[string]any{"sessionId": sid}, nil)
		return
	}

	if err := evalBundledModWithRetry(callCtx, ls.client, sid, bundle); err != nil {
		ls.removeDocScript(callCtx, sid, scriptID)
		_ = ls.client.Call(callCtx, "", "Target.detachFromTarget", map[string]any{"sessionId": sid}, nil)
		ls.mu.Lock()
		if ls.firstErr == nil {
			ls.firstErr = err
		}
		ls.mu.Unlock()
		return
	}

	ls.mu.Lock()
	latestBundle := ls.bundle
	ls.pages[info.ID] = &attachedPage{
		TargetID:  info.ID,
		SessionID: sid,
		Title:     info.Title,
		URL:       info.URL,
		ScriptID:  scriptID,
	}
	ls.mu.Unlock()

	if latestBundle != bundle {
		ls.removeDocScript(callCtx, sid, scriptID)
		if newID, err := ls.addDocScript(callCtx, sid, latestBundle); err == nil && newID != "" {
			ls.mu.Lock()
			if pg, ok := ls.pages[info.ID]; ok {
				pg.ScriptID = newID
			}
			ls.mu.Unlock()
		}
		_ = evalBundledMod(callCtx, ls.client, sid, latestBundle)
	}
}

func (ls *liveSession) signalReady() {
	select {
	case ls.readyCh <- struct{}{}:
	default:
	}
}

func evalBundledModWithRetry(ctx context.Context, c *CDPClient, sessionID, bundle string) error {
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := evalScriptWithRetry(ctx, c, sessionID, bundle, &res, 3); err != nil {
		return err
	}
	if !res.OK && res.Error != "" {
		return errors.New(res.Error)
	}
	return nil
}

func evalBundledMod(ctx context.Context, c *CDPClient, sessionID, bundle string) error {
	var res struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := evalScript(ctx, c, sessionID, bundle, &res); err != nil {
		return err
	}
	if !res.OK && res.Error != "" {
		return errors.New(res.Error)
	}
	return nil
}

func directCDPTeardown(ctx context.Context, wsURL string) (int, error) {
	c, err := DialCDP(ctx, wsURL)
	if err != nil {
		return 0, err
	}
	defer c.Close()

	var resp struct {
		TargetInfos []cdpTargetInfo `json:"targetInfos"`
	}
	if err := c.Call(ctx, "", "Target.getTargets", nil, &resp); err != nil {
		return 0, err
	}

	restored := 0
	for _, ti := range resp.TargetInfos {
		t := ti.asTarget()
		if !isEligiblePageTarget(t) {
			continue
		}
		var attachResp struct {
			SessionID string `json:"sessionId"`
		}
		if err := c.Call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": t.ID, "flatten": true}, &attachResp); err != nil {
			continue
		}
		_ = c.Call(ctx, attachResp.SessionID, "Page.setBypassCSP", map[string]any{"enabled": false}, nil)
		if evalScript(ctx, c, attachResp.SessionID, teardownExpr, nil) == nil {
			restored++
		}
		_ = c.Call(ctx, "", "Target.detachFromTarget", map[string]any{"sessionId": attachResp.SessionID}, nil)
	}
	return restored, nil
}

func spawnKeeperAndWait(appID, wsURL, scriptPath string, isolated bool) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	args := []string{"_keep", "--app", appID, "--ws", wsURL, "--script", scriptPath}
	if isolated {
		args = append(args, "--isolated")
	}
	pid, err := spawnHiddenHelper(exe, args)
	if err != nil {
		return err
	}
	key := target.SessionKey(appID, isolated)
	for deadline := time.Now().Add(800 * time.Millisecond); time.Now().Before(deadline); {
		if s, ok := target.LoadSessions()[key]; ok && s.KeeperPID == pid && s.KeeperAddr != "" {
			return nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

func startKeeperServer(onReplace func() int, onUndo func() int) (string, string, func(), <-chan struct{}, *atomic.Bool, error) {
	var rawTok [16]byte
	if _, err := rand.Read(rawTok[:]); err != nil {
		return "", "", nil, nil, nil, err
	}
	token := hex.EncodeToString(rawTok[:])

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return "", "", nil, nil, nil, err
	}

	stopCh := make(chan struct{})
	var stopOnce sync.Once
	var controlled atomic.Bool
	triggerStop := func() { stopOnce.Do(func() { close(stopCh) }) }

	srv := &http.Server{
		ReadHeaderTimeout: time.Second,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost || r.Header.Get("X-Voodoo-Token") != token {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			var pages int
			switch r.URL.Path {
			case "/replace":
				controlled.Store(true)
				pages = onReplace()
			case "/undo":
				controlled.Store(true)
				pages = onUndo()
			default:
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"pages":` + strconv.Itoa(pages) + `}`))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			triggerStop()
		}),
	}
	go func() { _ = srv.Serve(ln) }()

	var closeOnce sync.Once
	closeFn := func() {
		closeOnce.Do(func() {
			sCtx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
			_ = srv.Shutdown(sCtx)
			cancel()
			_ = srv.Close()
			_ = ln.Close()
		})
	}
	return ln.Addr().String(), token, closeFn, stopCh, &controlled, nil
}

func notifyKeeper(appID string, isolated bool, action string) (int, bool) {
	sess, ok := target.LoadSessions()[target.SessionKey(appID, isolated)]
	if !ok || sess.KeeperAddr == "" {
		return 0, false
	}

	req, err := http.NewRequest(http.MethodPost, "http://"+sess.KeeperAddr+"/"+action, nil)
	if err != nil {
		return 0, false
	}
	req.Header.Set("X-Voodoo-Token", sess.KeeperToken)

	resp, err := keeperHTTP.Do(req)
	if err != nil {
		_ = target.UpdateSessionKeeper(appID, isolated, 0, "", "", "")
		return 0, false
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		_ = target.UpdateSessionKeeper(appID, isolated, 0, "", "", "")
		return 0, false
	}

	var body struct {
		Pages int `json:"pages"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	_ = target.UpdateSessionKeeper(appID, isolated, 0, "", "", "")
	return body.Pages, true
}

func clearKeeperIfOwner(appID string, isolated bool, pid int) {
	if s, ok := target.LoadSessions()[target.SessionKey(appID, isolated)]; ok && s.KeeperPID == pid {
		_ = target.UpdateSessionKeeper(appID, isolated, 0, "", "", "")
	}
}

type bundleSidecar struct {
	URL   string `json:"url"`
	WSURL string `json:"wsUrl"`
	Token string `json:"token"`
}

type bundleConfig struct {
	App     string         `json:"app"`
	Sidecar *bundleSidecar `json:"sidecar,omitempty"`
}

func resolveSidecar(ctx context.Context, autoStart bool) (*sidecar.Info, error) {
	if autoStart {
		info, _, err := sidecar.Ensure(ctx, 0)
		return info, err
	}
	info, _ := sidecar.Active(ctx)
	return info, nil
}

func bundleSidecarFromInfo(info *sidecar.Info) *bundleSidecar {
	if info == nil {
		return nil
	}
	return &bundleSidecar{URL: info.URL, WSURL: info.WSURL, Token: info.Token}
}

func buildBundle(scriptName, userCode, revSHA256 string, cfg bundleConfig) string {
	revJSON, _ := json.Marshal(revSHA256)
	nameJSON, _ := json.Marshal(scriptName)
	cfgJSON, _ := json.Marshal(cfg)
	cleanName := strings.ReplaceAll(scriptName, " ", "_")
	return fmt.Sprintf("(%s)(%s, %s, async function(voodoo) {\n%s\n}, %s)\n//# sourceURL=voodoo://%s",
		strings.TrimSpace(payloadJS), string(revJSON), string(nameJSON), userCode, string(cfgJSON), cleanName)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func readScriptWithRetry(path string) ([]byte, error) {
	if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
		return data, nil
	}
	time.Sleep(25 * time.Millisecond)
	return os.ReadFile(path)
}

func clearStaleAppliedMod(appID string, isolated bool, absScript string) {
	if rec, ok := target.LoadAppliedMods()[target.SessionKey(appID, isolated)]; ok {
		if !strings.EqualFold(filepath.Clean(rec.EntryPath), filepath.Clean(absScript)) {
			_ = target.DeleteAppliedMod(appID, isolated)
		}
	}
}
