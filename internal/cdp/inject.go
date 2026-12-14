package cdp

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

//go:embed payload.js
var payloadJS string

const teardownExpr = `(function () {
  var count = 0;
  if (window.__voodoo && typeof window.__voodoo.teardown === "function") {
    window.__voodoo.teardown();
    count++;
  }

  return count;
})()`

type attachedPage struct {
	target.InjectedPage
	SessionID string
}

type liveSession struct {
	appID, tabID, navURL string
	owner                string
	browser              bool
	managed              bool
	isolatedChrome       bool
	fetch                *interceptor

	client *CDPClient
	ctx    context.Context
	cancel context.CancelFunc

	mu        sync.Mutex
	bundle    string
	pages     map[string]*attachedPage
	attaching map[string]string
	closed    bool
	firstErr  error

	readyCh chan struct{}
	ready   atomic.Bool
	partial atomic.Bool
	wg      sync.WaitGroup
}

func startLiveSession(ctx context.Context, k keeperConfig, bundle string, sc *sidecar.Info) (*liveSession, error) {
	client, err := DialCDP(ctx, k.WSURL)
	if err != nil {
		return nil, err
	}
	sessCtx, cancel := context.WithCancel(context.Background())
	ls := &liveSession{
		client:         client,
		isolatedChrome: k.Isolated && k.Browser && k.AppID == "chrome",
		appID:          k.AppID, tabID: k.TabID, navURL: k.URL, browser: k.Browser, managed: k.Managed,
		ctx:       sessCtx,
		cancel:    cancel,
		bundle:    bundle,
		pages:     make(map[string]*attachedPage),
		attaching: make(map[string]string),
		readyCh:   make(chan struct{}, 1),
	}

	if len(k.Intercepts) > 0 || k.Managed {
		ls.fetch, err = newInterceptor(ls, k.Intercepts, k.WSURL, sc)
		if err != nil {
			ls.Close()
			return nil, err
		}
	}
	return ls, nil
}

// Stop admitting page attachments and reloads before taking the final page
// snapshot. In-flight workers still need the connection to unwind.
func (ls *liveSession) stopWorkers() bool {
	ls.mu.Lock()
	if ls.closed {
		ls.mu.Unlock()
		return false
	}
	ls.closed = true
	ls.mu.Unlock()
	ls.cancel()
	ls.wg.Wait()
	return true
}

func (ls *liveSession) Close() error {
	if !ls.stopWorkers() {
		return nil
	}
	return ls.closeConnection()
}

func (ls *liveSession) closeConnection() error {
	if ls.fetch != nil {
		ls.fetch.close()
	}
	return ls.client.Close()
}

func (ls *liveSession) discoverPages(ctx context.Context) ([]target.InjectedPage, error) {
	// Discovery immediately fires targetCreated, so the keeper must own the session first.
	ls.client.live.Store(ls)
	if err := ls.client.Call(ctx, "", "Target.setDiscoverTargets", map[string]bool{"discover": true}, nil); err != nil {
		return nil, err
	}
	infos, _ := ls.client.targets(ctx)
	for _, t := range infos {
		ls.considerTarget(t.asTarget())
	}
	for {
		ls.mu.Lock()
		if len(ls.attaching) == 0 {
			if len(ls.pages) != 0 {
				pages := make([]target.InjectedPage, 0, len(ls.pages))
				for _, p := range ls.pages {
					pages = append(pages, p.InjectedPage)
				}
				ls.mu.Unlock()
				return pages, nil
			}
			if err := ls.firstErr; err != nil {
				ls.mu.Unlock()
				return nil, err
			}
		}
		ls.mu.Unlock()

		select {
		case <-ls.ctx.Done():
			ls.mu.Lock()
			err := ls.firstErr
			ls.mu.Unlock()
			if err == nil {
				err = errors.New("selected tab detached")
			}
			return nil, err
		case <-ls.readyCh:
		case <-ctx.Done():
			return nil, fmt.Errorf("waiting for an eligible app page: %w", ctx.Err())
		}
	}
}

func (ls *liveSession) clonePages() []attachedPage {
	ls.mu.Lock()
	defer ls.mu.Unlock()
	pages := make([]attachedPage, 0, len(ls.pages))
	for _, p := range ls.pages {
		pages = append(pages, *p)
	}
	return pages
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
	if ls.closed {
		ls.mu.Unlock()
		return 0, errors.New("page session is closing")
	}
	ls.wg.Add(1)
	ls.bundle = newBundle
	ls.mu.Unlock()
	defer ls.wg.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ls.ctx, cancel)
	defer stop()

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

func (ls *liveSession) finish(undo bool) int {
	if !ls.stopWorkers() {
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	restored := 0
	for _, p := range ls.clonePages() {
		ls.removeDocScript(ctx, p.SessionID, p.ScriptID)
		if !undo || evalScript(ctx, ls.client, p.SessionID, ownedTeardown(ls.owner), nil) == nil {
			restored++
		} else {
			ls.partial.Store(true)
		}
	}
	_ = ls.closeConnection()
	return restored
}

// Run on the reader so detach cannot be lost behind telemetry. Never wait on CDP here.
func (ls *liveSession) targetEvent(method string, data json.RawMessage) {
	switch method {
	case "Target.targetCreated", "Target.targetInfoChanged":
		var p struct{ TargetInfo cdpTargetInfo }
		if json.Unmarshal(data, &p) == nil {
			ls.considerTarget(p.TargetInfo.asTarget())
		}
	case "Target.targetDestroyed", "Target.detachedFromTarget":
		var p struct{ TargetID, SessionID string }
		if json.Unmarshal(data, &p) != nil || p.TargetID == "" && p.SessionID == "" {
			return
		}
		ls.mu.Lock()
		for id, page := range ls.pages {
			if id == p.TargetID || page.SessionID == p.SessionID {
				p.TargetID, p.SessionID = id, page.SessionID
				delete(ls.pages, id)
				break
			}
		}
		for id, sid := range ls.attaching {
			if id == p.TargetID || sid != "" && sid == p.SessionID {
				p.TargetID = id
				ls.attaching[id] = "-"
				break
			}
		}
		ls.mu.Unlock()
		if ls.fetch != nil && p.SessionID != "" {
			ls.fetch.sessions.Delete(p.SessionID)
		}
		if ls.tabID != "" && ls.tabID == p.TargetID {
			ls.cancel()
		}
	}
}

func (ls *liveSession) considerTarget(info target.CDPTarget) {
	if ls.tabID != "" && ls.tabID != info.ID {
		return
	}
	if ls.appID == "discord" {
		u, err := url.Parse(info.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || (u.Hostname() != "discord.com" && !strings.HasSuffix(u.Hostname(), ".discord.com")) {
			return
		}
	}
	if ls.appID == "obsidian" && !strings.HasPrefix(info.URL, "app://obsidian.md/") && info.URL != "about:blank" {
		return
	}
	blank := info.URL == "about:blank" && info.Type == "page" && ((ls.browser && ls.tabID == info.ID) || (ls.appID == "obsidian" && info.OpenerID != "" && info.CanAccessOpener))
	if !isEligiblePageTarget(info) && !blank && !selectedRunner(info, ls.tabID, ls.isolatedChrome) {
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
	if _, ok := ls.attaching[info.ID]; ok {
		ls.mu.Unlock()
		return
	}
	ls.attaching[info.ID] = ""
	bundle := ls.bundle
	ls.wg.Add(1)
	ls.mu.Unlock()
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

	sid, err := ls.client.attach(callCtx, info.ID)
	if err != nil {
		ls.failed(err)
		return
	}

	attached := false
	var scriptID string
	defer func() {
		if attached {
			return
		}
		cleanup, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if scriptID != "" {
			// Evaluation may have succeeded even when the reply was lost.
			ls.removeDocScript(cleanup, sid, scriptID)
			if err := evalScript(cleanup, ls.client, sid, ownedTeardown(ls.owner), nil); err != nil {
				ls.partial.Store(true)
			}
		}
		if ls.fetch != nil {
			ls.fetch.sessions.Delete(sid)
			_ = ls.client.Call(cleanup, sid, "Fetch.disable", nil, nil)
		}
		ls.client.detach(cleanup, sid)
	}()
	ls.mu.Lock()
	if ls.closed || ls.attaching[info.ID] == "-" {
		ls.mu.Unlock()
		return
	}
	ls.attaching[info.ID] = sid
	ls.mu.Unlock()
	if err := ls.client.Call(callCtx, sid, "Page.enable", nil, nil); err != nil {
		ls.failed(err)
		return
	}
	if ls.appID == "obsidian" && info.URL == "about:blank" {
		var opener struct{ TargetInfo cdpTargetInfo }
		var trusted bool
		if ls.client.Call(callCtx, "", "Target.getTargetInfo", map[string]string{"targetId": info.OpenerID}, &opener) != nil ||
			opener.TargetInfo.TargetID != info.OpenerID || opener.TargetInfo.Type != "page" || !strings.HasPrefix(opener.TargetInfo.URL, "app://obsidian.md/") ||
			evalScript(callCtx, ls.client, sid, obsidianPopout, &trusted) != nil || !trusted {
			return
		}
	}
	if !ls.browser && !ls.managed {
		_ = ls.client.Call(callCtx, sid, "Page.setBypassCSP", map[string]any{"enabled": true}, nil)
	}
	if ls.fetch != nil {
		if err := ls.fetch.attach(callCtx, sid); err != nil {
			ls.failed(err)
			return
		}
	}

	scriptID, err = ls.addDocScript(callCtx, sid, bundle)
	if err != nil {
		ls.failed(err)
		return
	}

	if ls.navURL != "" {
		err = navigate(callCtx, ls.client, sid, ls.navURL)
		info.URL = ls.navURL
	}
	if err == nil && selectedRunner(info, ls.tabID, ls.isolatedChrome) && strings.Contains(bundle, "dino-multiverse") {
		err = ls.client.Call(callCtx, sid, "Runtime.evaluate", map[string]any{"includeCommandLineAPI": true, "expression": runnerRef, "returnByValue": true}, nil)
	}
	if err == nil {
		err = evalBundledMod(callCtx, ls.client, sid, bundle)
	}
	if err != nil && info.URL == "chrome://dino/" {
		_ = evalScript(callCtx, ls.client, sid, "delete window.__voodooDinoHost", nil)
	}
	if err != nil {
		ls.failed(err)
		return
	}

	ls.mu.Lock()
	if ls.closed || ls.attaching[info.ID] != sid {
		ls.mu.Unlock()
		return
	}
	attached = true
	latestBundle := ls.bundle
	ls.pages[info.ID] = &attachedPage{
		InjectedPage: target.InjectedPage{TargetID: info.ID, Title: info.Title, URL: info.URL, ScriptID: scriptID},
		SessionID:    sid,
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

// Current Chromium builds keep the game in a module. Obtain only the
// keyboard listener that owns the game on the explicitly selected Dino tab.
const runnerRef = `(() => {
 if (!["chrome://dino/", "chrome-error://chromewebdata/"].includes(location.href) || window.__voodooDinoHost) return;
 const keys = getEventListeners(document).keydown || [];
 for (const {listener:r} of keys) {
  if (r?.horizon && r.tRex) {
   Object.defineProperty(window,"__voodooDinoHost",{value:r,configurable:true});
   return true;
  }
 }
})()`

func (ls *liveSession) failed(err error) {
	ls.mu.Lock()
	if ls.firstErr == nil {
		ls.firstErr = err
	}
	ls.mu.Unlock()
}

func (ls *liveSession) signalReady() {
	select {
	case ls.readyCh <- struct{}{}:
	default:
	}
}

func evalBundledMod(ctx context.Context, c *CDPClient, sessionID, bundle string) error {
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

func directCDPTeardown(ctx context.Context, res *target.AttachResult, tabID, claim string) (int, error) {
	c, err := DialCDP(ctx, res.BrowserWSURL)
	if err != nil {
		return 0, err
	}
	defer c.Close()

	infos, err := c.targets(ctx)
	if err != nil {
		return 0, err
	}

	expr := ownedTeardown(claim)
	restored := 0
	var failure error
	for _, ti := range infos {
		t := ti.asTarget()
		if (tabID != "" && t.ID != tabID) || (!isEligiblePageTarget(t) && !(tabID != "" && t.URL == "about:blank") && !selectedRunner(t, tabID, res.Isolated && res.AppID == "chrome")) {
			continue
		}
		sid, err := c.attach(ctx, t.ID)
		if err != nil {
			failure = errors.Join(failure, err)
			continue
		}
		var n int
		if err := evalScript(ctx, c, sid, expr, &n); err != nil {
			failure = errors.Join(failure, err)
		} else if n > 0 {
			restored++
		}
		c.detach(ctx, sid)
	}
	return restored, failure
}

func keeperRequestAllowed(r *http.Request, addr, token string) bool {
	if r.Method != http.MethodPost || r.Host != addr || r.URL.IsAbs() || r.URL.Host != "" ||
		r.ContentLength != 0 || r.URL.ForceQuery {
		return false
	}
	for name := range r.Header {
		if name == "Origin" || strings.HasPrefix(name, "Sec-Fetch-") {
			return false
		}
	}
	values := r.Header.Values("X-Voodoo-Token")
	if len(values) != 1 || subtle.ConstantTimeCompare([]byte(values[0]), []byte(token)) != 1 {
		return false
	}
	// Native intercept management uses only action and name as query keys.
	if r.URL.RawQuery != "" {
		q, err := url.ParseQuery(r.URL.RawQuery)
		if r.URL.Path != "/intercepts" || err != nil || len(q) != 2 || len(q["action"]) != 1 || len(q["name"]) != 1 {
			return false
		}
	}
	return true
}

func startKeeperServer(ls *liveSession) (string, string, func(), <-chan struct{}, *atomic.Bool, error) {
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
	var controlled atomic.Bool

	srv := &http.Server{
		ReadHeaderTimeout: time.Second,
		ReadTimeout:       2 * time.Second,
		WriteTimeout:      8 * time.Second,
		IdleTimeout:       10 * time.Second,
		MaxHeaderBytes:    8 << 10,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !keeperRequestAllowed(r, ln.Addr().String(), token) {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			if !ls.ready.Load() {
				http.Error(w, "keeper starting", http.StatusConflict)
				return
			}
			var pages int
			switch r.URL.Path {
			case "/intercepts":
				ls.manage(w, r)
				return
			case "/undo":
				if !controlled.CompareAndSwap(false, true) {
					http.Error(w, "keeper already stopping", http.StatusConflict)
					return
				}
				pages = ls.finish(true)
			default:
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"pages":` + strconv.Itoa(pages) + `}`))
			if fl, ok := w.(http.Flusher); ok {
				fl.Flush()
			}
			close(stopCh)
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

func validKeeper(s target.Session) bool {
	host, port, err := net.SplitHostPort(s.KeeperAddr)
	n, e := strconv.Atoi(port)
	return err == nil && e == nil && host == "127.0.0.1" && n > 0 && n <= 65535 && s.KeeperToken != ""
}

func notifyKeeper(ctx context.Context, sess target.Session) (int, bool, error) {
	if sess.Managed {
		return stopManaged(ctx, sess)
	}
	if !validKeeper(sess) {
		return 0, false, nil
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+sess.KeeperAddr+"/undo", nil)
	if err != nil {
		return 0, false, err
	}
	req.Header.Set("X-Voodoo-Token", sess.KeeperToken)

	resp, err := keeperHTTP.Do(req)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.DeadlineExceeded) {
			return 0, false, err
		}
		sess.ClearKeeper()
		return 0, false, nil
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusConflict {
		return 0, false, fmt.Errorf("another mod operation is in progress for %s", sess.AppID)
	}
	defer sess.ClearKeeper()
	if resp.StatusCode != http.StatusOK {
		return 0, false, nil
	}
	var body struct {
		Pages int `json:"pages"`
	}
	err = json.NewDecoder(resp.Body).Decode(&body)
	return body.Pages, err == nil, err
}

type bundleSidecar struct {
	URL   string `json:"url"`
	WSURL string `json:"wsUrl"`
	Token string `json:"token"`
}

type bundleConfig struct {
	Owner        string         `json:"owner,omitempty"`
	Mod          string         `json:"mod,omitempty"`
	Schema       int            `json:"schema,omitempty"`
	Priority     int32          `json:"priority,omitempty"`
	Capabilities []string       `json:"capabilities,omitempty"`
	Browser      bool           `json:"browser,omitempty"`
	Tab          string         `json:"tab,omitempty"`
	App          string         `json:"app"`
	Sidecar      *bundleSidecar `json:"sidecar,omitempty"`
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

func Bundle(ctx context.Context, app target.App, path string, data []byte, startSidecar bool) (string, error) {
	if app.Kind != "" && app.Kind != target.KindElectron {
		return "", errors.New("persistent bundles require Electron")
	}
	info, err := resolveSidecar(ctx, startSidecar)
	if err != nil {
		return "", err
	}
	return buildBundle(filepath.Base(path), string(data), SHA256(data), bundleConfig{App: app.ID, Sidecar: bundleSidecarFromInfo(info)}), nil
}

const obsidianPopout = `(location.href==="about:blank" && window.origin==="app://obsidian.md" && !!window.opener && window.opener.location.href.startsWith("app://obsidian.md/"))`

func buildBundle(scriptName, userCode, revSHA256 string, cfg bundleConfig) string {
	if cfg.Browser {
		cfg.Tab = SHA256([]byte(cfg.Tab))[:16]
		cfg.Sidecar = nil
	}
	revJSON, _ := json.Marshal(revSHA256)
	nameJSON, _ := json.Marshal(scriptName)
	cfgJSON, _ := json.Marshal(cfg)
	cleanName := strings.ReplaceAll(scriptName, " ", "_")
	guard := ""
	if !cfg.Browser && cfg.App == "obsidian" {
		guard = `(location.href.startsWith("app://obsidian.md/") || ` + obsidianPopout + " ) && "
	}
	if !cfg.Browser && cfg.App == "discord" {
		guard = `(location.protocol === "https:" && (location.hostname === "discord.com" || location.hostname.endsWith(".discord.com"))) && `
	}
	return guard + fmt.Sprintf("(%s)(%s, %s, async function(voodoo) {\n%s\n}, %s)\n//# sourceURL=voodoo://%s",
		strings.TrimSpace(payloadJS), string(revJSON), string(nameJSON), userCode, string(cfgJSON), cleanName)
}

func SHA256(b []byte) string {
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

func ClearStaleAppliedMod(appID string, isolated bool, absScript string) {
	if rec, ok := target.LoadAppliedMods()[target.SessionKey(appID, isolated)]; ok {
		if !strings.EqualFold(filepath.Clean(rec.EntryPath), filepath.Clean(absScript)) {
			_ = target.DeleteAppliedMod(appID, isolated)
		}
	}
}
