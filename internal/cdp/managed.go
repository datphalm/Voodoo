package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"voodoo/internal/runtime"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

type InstallRequest struct {
	Source          uintptr
	Record          target.AppliedMod
	Browser, Locked bool
	Tab, URL        string
}

func installManaged(ctx context.Context, opts target.InjectOptions, k keeperConfig, out *target.InjectResult, start time.Time) (*target.InjectResult, error) {
	sc, _, err := sidecar.Ensure(ctx, 0)
	if err != nil {
		return nil, err
	}
	current := target.LoadSessions()[target.SessionKey(k.AppID, k.Isolated)]
	if !current.Managed && validKeeper(current) {
		if _, _, err := notifyKeeper(ctx, current); err != nil {
			return nil, err
		}
	}
	rec := *opts.Mod
	rec.Isolated = k.Isolated
	data, err := sidecar.Call(ctx, sc, "apply", InstallRequest{Source: opts.SourceHWND, Record: rec, Locked: opts.Locked, Browser: k.Browser, Tab: k.TabID, URL: k.URL})
	if err != nil {
		return nil, err
	}
	if err = json.Unmarshal(data, out); err != nil {
		return nil, err
	}
	out.Managed = true
	out.ElapsedMs = float64(time.Since(start).Microseconds()) / 1000
	return out, nil
}

func stopManaged(ctx context.Context, s target.Session) (int, bool, error) {
	sc, _ := sidecar.Active(ctx)
	if sc == nil || sc.ControlToken == "" || s.Managed && (sc.ControlToken != s.KeeperToken || sc.PID != s.KeeperPID) {
		if ctx.Err() != nil {
			return 0, false, ctx.Err()
		}
		if s.Managed {
			s.ClearKeeper()
		}
		return 0, false, nil
	}
	raw, err := sidecar.Call(ctx, sc, "undo.target", map[string]any{"target": target.SessionKey(s.AppID, s.Isolated)})
	if err != nil {
		return 0, false, err
	}
	var out target.UndoResult
	err = json.Unmarshal(raw, &out)
	return out.CDPRestoredPages, err == nil && out.AppID != "", err
}

// One CDP connection owns every document-start script and Fetch pattern on a
// target. Commands run serially in the Sidecar; event readers use snapshots.
type Managed struct {
	claim   string
	live    *liveSession
	owner   target.Session
	sc      *sidecar.Info
	browser bool
	stack   []packageScript
}

type packageScript struct {
	meta   runtime.ModMeta
	bundle string
	rules  []*rule
}

func NewManaged(ctx context.Context, s target.Session, req InstallRequest, sc *sidecar.Info) (*Managed, error) {
	if s.KeeperToken != "" && s.KeeperToken != sc.ControlToken {
		return nil, errors.New("target already has a keeper")
	}
	k := keeperConfig{AppID: s.AppID, WSURL: s.BrowserWSURL, Isolated: s.Isolated, TabID: req.Tab, URL: req.URL, Browser: req.Browser, Managed: true}
	ls, err := startLiveSession(ctx, k, "", sc)
	if err != nil {
		return nil, err
	}
	s.TabID, s.KeeperPID, s.KeeperAddr, s.KeeperToken, s.Managed = req.Tab, sc.PID, sc.Addr, sc.ControlToken, true
	s.ScriptPath = req.Record.EntryPath
	id, err := ClaimPage(ctx, s, req.Tab, "mods", "")
	if err != nil {
		_ = ls.Close()
		return nil, err
	}
	s.KeeperClaim = id
	ls.owner = id
	if err := s.RegisterKeeper(); err != nil {
		_ = ls.Close()
		return nil, errors.Join(err, finishClaim(id, false))
	}
	return &Managed{live: ls, owner: s, sc: sc, browser: req.Browser, claim: id}, nil
}

func (m *Managed) Done() <-chan struct{} { return m.live.ctx.Done() }

func (m *Managed) Eval(ctx context.Context, tab, expression string) (json.RawMessage, error) {
	for _, p := range m.live.clonePages() {
		if p.TargetID == tab {
			var out json.RawMessage
			err := evalScript(ctx, m.live.client, p.SessionID, expression, &out)
			return out, err
		}
	}
	return nil, errors.New("mod page no longer attached")
}

func (m *Managed) Add(ctx context.Context, mod runtime.Manifest, script []byte, path string, wire []BinaryRule) ([]target.InjectedPage, error) {
	item := packageScript{meta: mod.Mod}
	cfg := bundleConfig{Owner: m.claim, App: m.owner.AppID, Tab: m.owner.TabID, Browser: m.browser, Mod: mod.Mod.ID, Priority: mod.Mod.Priority, Schema: mod.Mod.Schema, Capabilities: mod.Mod.Capabilities}
	if !m.browser && mod.Mod.Schema != 3 {
		cfg.Sidecar = bundleSidecarFromInfo(m.sc)
	}
	if len(script) > 0 {
		item.bundle = buildBundle(filepath.Base(path), string(script), SHA256(script), cfg)
	}
	for _, intercept := range mod.Intercepts {
		r, err := compileRule(intercept, m.sc)
		if err != nil {
			return nil, err
		}
		r.mod = mod.Mod.ID
		item.rules = append(item.rules, r)
	}
	for _, b := range wire {
		r, err := b.compile()
		if err != nil {
			return nil, err
		}
		r.mod = mod.Mod.ID
		item.rules = append(item.rules, r)
	}
	i, _ := slices.BinarySearchFunc(m.stack, item.meta, func(other packageScript, key runtime.ModMeta) int {
		return runtime.CompareMods(other.meta, key)
	})
	next := slices.Insert(slices.Clip(m.stack), i, item)
	if err := m.update(ctx, next); err != nil {
		return nil, err
	}
	pages := m.live.clonePages()
	out := make([]target.InjectedPage, len(pages))
	for i, p := range pages {
		out[i] = p.InjectedPage
	}
	return out, nil
}

func (m *Managed) Remove(ctx context.Context, id string) error {
	next := slices.DeleteFunc(slices.Clone(m.stack), func(x packageScript) bool { return x.meta.ID == id })
	if len(next) == len(m.stack) {
		return errors.New("unknown page mod")
	}
	return m.update(ctx, next)
}

func scriptPlan(stack []packageScript) (string, []*rule) {
	var b strings.Builder
	var rules []*rule
	ids := make([]string, 0, len(stack))
	for _, mod := range stack {
		rules = append(rules, mod.rules...)
		if mod.bundle != "" {
			ids = append(ids, mod.meta.ID)
		}
	}
	keep, _ := json.Marshal(ids)
	b.WriteString("(async()=>{const keep=new Set(" + string(keep) + ");const root=window.__voodoo;if(root?.mods){for(const [id,mod] of root.mods)if(!keep.has(id))mod.teardown();if(!keep.size)root.teardown()}\n")
	for _, mod := range stack {
		if mod.bundle != "" {
			b.WriteString("{const result=await (")
			b.WriteString(mod.bundle)
			b.WriteString("\n);if(result?.ok===false)return result}\n")
		}
	}
	b.WriteString("return {ok:true}})()")
	return b.String(), rules
}

func (m *Managed) update(ctx context.Context, next []packageScript) error {
	ls := m.live
	bundle, rules := scriptPlan(next)
	if len(rules) > 512 || len(bundle) > 16<<20 {
		return errors.New("target mod stack exceeds limit")
	}
	if err := ls.fetch.setRules(ctx, rules); err != nil {
		return err
	}
	if !ls.ready.Load() {
		ls.bundle = bundle
		if _, err := ls.discoverPages(ctx); err != nil {
			return err
		}
		ls.ready.Store(true)
	} else if _, err := ls.Reload(ctx, bundle); err != nil {
		previous, old := scriptPlan(m.stack)
		repair, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		revert := ls.fetch.setRules(repair, old)
		_, reload := ls.Reload(repair, previous)
		return errors.Join(err, revert, reload)
	}
	m.stack = next
	return nil
}

func (m *Managed) Intercepts(ctx context.Context, action, name string) ([]InterceptStatus, error) {
	return m.live.fetch.manage(ctx, action, name)
}

func (m *Managed) Close() (int, error) {
	expected := len(m.live.clonePages())
	n := m.live.finish(true)
	m.owner.ClearKeeper()
	return n, finishClaim(m.claim, m.live.partial.Load() || n < expected || expected == 0 && len(m.stack) > 0)
}

func managedIntercepts(ctx context.Context, s target.Session, action, name string) ([]InterceptStatus, error) {
	sc, _ := sidecar.Active(ctx)
	if sc == nil || s.KeeperToken != sc.ControlToken {
		return nil, errors.New("stale keeper")
	}
	b, err := sidecar.Call(ctx, sc, "intercepts", map[string]string{"target": target.SessionKey(s.AppID, s.Isolated), "action": action, "name": name})
	if err != nil {
		return nil, err
	}
	var out []InterceptStatus
	err = json.Unmarshal(b, &out)
	return out, err
}
