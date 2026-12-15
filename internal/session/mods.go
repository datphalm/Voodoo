package session

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/studio"
	"voodoo/internal/target"
	"voodoo/internal/uia"
	"voodoo/internal/vdp"
)

func (w *workspace) driver(ctx context.Context, d runtime.DriverSpec) (graph.GraphProvider, error) {
	if d.Transport == "stdio" {
		return vdp.StartOwned(ctx, journal.Default(), d.Command, d.Args...)
	}
	hello, err := vdp.SessionFromEnv()
	if err != nil {
		return nil, err
	}
	return vdp.DialPipe(ctx, d.Pipe, hello)
}

type installedPackage struct {
	req      cdp.InstallRequest
	manifest runtime.Manifest
	script   []byte
	wire     []cdp.BinaryRule
	hooks    []runtime.Hook
}

func (w *workspace) apply(ctx context.Context, req cdp.InstallRequest) (*target.InjectResult, error) {
	rec := req.Record
	loaded, err := modpkg.Load(ctx, rec.ManifestPath, nil)
	if err != nil {
		return nil, err
	}
	if loaded.Manifest.Mod.ID != rec.ModID || loaded.EntryPath != rec.EntryPath || rec.Mode != target.ModeCDP || !loaded.Manifest.MatchesApp(target.App{ID: rec.AppID, Name: rec.AppID}) && !slices.ContainsFunc(loaded.Manifest.Mod.Targets, func(t string) bool {
		return strings.EqualFold(t, strings.TrimSuffix(filepath.Base(w.session.ExePath), ".exe"))
	}) {
		return nil, errors.New("mod identity or target changed during apply")
	}
	if err = loaded.Validate(req.Locked); err != nil {
		return nil, err
	}
	m := loaded.Manifest
	id := m.Mod.ID
	if w.packages[id] == nil && w.mods.HasMod(id) {
		return nil, errors.New("undo the active blueprint before installing this package")
	}
	if w.mods.Len() >= 64 && w.packages[id] == nil {
		return nil, errors.New("target mod limit reached")
	}
	var script []byte
	if loaded.EntryPath != "" {
		script, err = os.ReadFile(loaded.EntryPath)
		if err != nil {
			return nil, err
		}
		if len(script) == 0 || len(script) > 2<<20 {
			return nil, errors.New("invalid entry size")
		}
	}
	if req.Locked || m.Lock != nil && m.Lock.Required {
		if err := runtime.VerifyLock(loaded.Dir); err != nil {
			return nil, err
		}
	}
	for i, d := range m.Drivers {
		if d.Transport == "stdio" && !filepath.IsAbs(d.Command) {
			if !filepath.IsLocal(d.Command) {
				return nil, errors.New("driver path must stay in package")
			}
			m.Drivers[i].Command = filepath.Join(loaded.Dir, d.Command)
		}
	}
	wire, err := cdp.BinaryRules(&m, w.observe)
	if err != nil {
		return nil, err
	}
	if w.managed != nil && req.Tab != "" && w.session.TabID != req.Tab {
		return nil, errors.New("another tab owns this stack, undo it before changing tabs")
	}
	if w.managed != nil && req.URL != "" {
		return nil, errors.New("cannot navigate an active mod stack during installation")
	}
	var hooks []runtime.Hook
	if m.Layer != nil {
		if !m.Layer.ClickThrough || m.Layer.Target != "" && m.Layer.Target != "self" && m.Layer.Target != rec.AppID {
			return nil, errors.New("layer must be click-through on the selected target")
		}
		hooks = append(hooks, w.resourceHook(id, "layer", "layer", Request{PID: uint32(w.session.PID), Config: layerSettings(m)}))
	}
	if m.Expose != nil {
		hooks = append(hooks, w.resourceHook(id, "expose", "graph", Request{Config: raw(m.Expose)}))
	}
	if err := w.mods.Preflight(m, hooks...); err != nil {
		return nil, err
	}
	pkg := &installedPackage{req: req, manifest: m, script: script, wire: wire, hooks: hooks}
	old := w.packages[id]
	if old != nil {
		if err := w.remove(ctx, id); err != nil {
			return nil, err
		}
	}
	out, err := w.install(ctx, pkg)
	if err != nil && old != nil && w.packages[id] == nil {
		repair, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if w.managed != nil && len(w.packages) == 0 {
			_, closeErr := w.managed.Close()
			err = errors.Join(err, closeErr)
			w.managed = nil
		}
		if _, restoreErr := w.install(repair, old); restoreErr != nil {
			err = errors.Join(err, fmt.Errorf("restore previous package: %w", restoreErr))
		}
	}
	return out, err
}

func (w *workspace) install(ctx context.Context, pkg *installedPackage) (*target.InjectResult, error) {
	req, m := pkg.req, pkg.manifest
	rec, id := req.Record, m.Mod.ID
	var err error
	info := w.host.sc.Info()
	if w.managed == nil {
		w.session = target.LoadSessions()[w.id]
		w.managed, err = cdp.NewManaged(ctx, w.session, req, &info)
		if err != nil {
			return nil, err
		}
		w.session.TabID = req.Tab
		w.host.watch(w, w.managed.Done())
	}
	pages, err := w.managed.Add(ctx, m, pkg.script, rec.EntryPath, pkg.wire)
	if err != nil {
		return nil, err
	}
	rollback := func(cause error) error {
		// A failed host rollback retains its dependencies until undo is retried.
		if w.mods.Draining(id) {
			w.packages[id] = pkg
			return cause
		}
		repair, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		return errors.Join(cause, w.managed.Remove(repair, id))
	}
	if m.Mod.Schema == 3 && (slices.Contains(m.Mod.Capabilities, "graph") || slices.Contains(m.Mod.Capabilities, "state") || slices.Contains(m.Mod.Capabilities, "shader") || slices.Contains(m.Mod.Capabilities, "ghost") || slices.ContainsFunc(m.Rules, func(r runtime.Rule) bool { return r.Action == "bus.deliver" })) {
		tab := req.Tab
		if tab == "" && len(pages) > 0 {
			tab = pages[0].TargetID
		}
		if err := w.attachPage(ctx, tab); err != nil {
			return nil, rollback(err)
		}
	}
	w.installSource = req.Source
	defer func() { w.installSource = 0 }()
	if err := w.installRules(ctx, m, pkg.hooks...); err != nil {
		return nil, rollback(err)
	}
	if err := target.SaveAppliedMod(rec); err != nil {
		return nil, rollback(errors.Join(err, w.mods.UndoMod(id)))
	}
	pkg.req.URL = ""
	w.packages[id] = pkg
	if a := m.Anchors; len(a.Selectors)+len(a.Globals)+len(a.Bridges) > 0 {
		for _, p := range pages {
			if len(w.references) >= 64 {
				break
			}
			if err := w.deep(ctx, modpkg.DeepRequest{Tab: p.TargetID, Name: id, Anchors: a}); err != nil {
				w.report(err)
			}
		}
	}
	endpoints := map[string]string{}
	if w.owners["expose"] == id && w.gateway != nil {
		endpoints["expose"] = w.gateway.URL()
	}
	if w.owners["replay"] == id && w.tape != nil {
		endpoints["replay"] = w.tape.URL
	}
	if w.owners["relay"] == id && w.room != nil {
		endpoints["relay"] = w.room.URL()
	}
	return &target.InjectResult{AppID: rec.AppID, PID: w.session.PID, Port: w.session.Port, Isolated: rec.Isolated, Mode: rec.Mode, ScriptPath: rec.EntryPath, SidecarURL: info.URL, Pages: pages, Managed: true, Endpoints: endpoints}, nil
}

func (w *workspace) installRules(ctx context.Context, m runtime.Manifest, hooks ...runtime.Hook) error {
	if err := w.mods.Install(ctx, m, hooks...); err != nil {
		return err
	}
	if w.uiGrant == m.Mod.ID {
		w.uiGrant = ""
	}
	return nil
}

func (w *workspace) unpinPage() error {
	if w.page == nil || w.pagePinned {
		return nil
	}
	w.page = nil
	return w.graph.Unregister("cdp")
}

// Release a stack-owned page after the last removal or a failed apply.
// Recovery in apply retains the page until the previous package is restored.
func (w *workspace) detachManaged() error {
	_, err := w.managed.Close()
	w.managed = nil
	return errors.Join(err, w.unpinPage())
}

func (w *workspace) cleanupFailedApply(err error) error {
	if err != nil && len(w.packages) == 0 && w.managed != nil {
		return errors.Join(err, w.detachManaged())
	}
	return err
}

func (w *workspace) remove(ctx context.Context, id string) error {
	if w.commands != nil && w.commands.owner == id {
		if err := w.stopCommands(); err != nil {
			return err
		}
	}
	if _, ok := w.packages[id]; !ok {
		return errors.New("unknown package")
	}
	if w.mods.HasMod(id) {
		if err := w.mods.UndoMod(id); err != nil {
			return err
		}
	}
	if w.managed != nil {
		if len(w.packages) == 1 {
			if err := w.detachManaged(); err != nil {
				return err
			}
		} else if err := w.managed.Remove(ctx, id); err != nil {
			return err
		}
	}
	for k := range w.references {
		if k[0] == id {
			delete(w.references, k)
		}
	}
	if err := target.DeleteModRecord(w.session.AppID, w.session.Isolated, id); err != nil {
		return err
	}
	delete(w.packages, id)
	return nil
}

func (w *workspace) resourceHook(id, kind, cap string, r Request) runtime.Hook {
	return runtime.Hook{Target: kind, Capability: cap, Exclusive: true, Install: func(ctx context.Context) (runtime.Undo, error) {
		return w.installResource(ctx, id, kind, r)
	}}
}

func (w *workspace) installResource(ctx context.Context, id, kind string, r Request) (runtime.Undo, error) {
	if w.owners[kind] != "" {
		return nil, fmt.Errorf("%s is already owned by %s", kind, w.owners[kind])
	}
	start, stop := kind+".start", kind+".stop"
	switch kind {
	case "layer", "graft":
		start, stop = kind+".attach", kind+".detach"
	case "relay":
		start, stop = "relay.serve", "relay.leave"
	}
	if _, err := w.resource(ctx, start, r); err != nil {
		return nil, err
	}
	w.owners[kind] = id
	return func(rollback context.Context) error {
		delete(w.owners, kind)
		_, err := w.resource(rollback, stop, Request{})
		if err != nil {
			w.owners[kind] = id
		}
		return err
	}, nil
}

func (w *workspace) actions() map[string]runtime.Handler {
	return map[string]runtime.Handler{
		"room.sync":   {Run: w.syncRoom},
		"bus.deliver": {Bind: w.bindAction},
		"shader.install": {Run: func(ctx context.Context, id string, r runtime.Rule, e graph.Event) (runtime.Undo, error) {
			if r.Args != "" && r.Args != "{}" {
				return nil, errors.New("shader.install takes no arguments")
			}
			if _, err := w.shaderCommand(ctx, "shader.install", Request{}); err != nil {
				return nil, err
			}
			w.shaderRules++
			return func(ctx context.Context) error { return w.releaseShader(ctx, id) }, nil
		}},
		"uia.action": {Bind: w.bindAction},
		"layer":      {Bind: w.bindAction},
		"shader":     {Bind: w.bindAction},
		"ghost":      {Bind: w.bindAction},
		"uia.attach": {Run: func(ctx context.Context, id string, r runtime.Rule, e graph.Event) (runtime.Undo, error) {
			if slices.Contains(w.graph.Providers(), "uia") {
				if w.owners["uia"] != "" {
					return nil, errors.New("UIA already attached")
				}
				if err := w.graph.Unregister("uia"); err != nil {
					return nil, err
				}
			}
			opts := uia.Options{PID: uint32(w.session.PID)}
			if w.native != nil {
				opts.PID = w.native.PID
				opts.HWND = w.native.HWND
			}
			if opts.PID == 0 && opts.HWND == 0 {
				return nil, errors.New("UIA needs an explicit window or process")
			}
			if err := w.ui(ctx, opts); err != nil {
				return nil, err
			}
			w.owners["uia"] = id
			return func(context.Context) error {
				if err := w.graph.Unregister("uia"); err != nil {
					return err
				}
				delete(w.owners, "uia")
				return nil
			}, nil
		}},
		"branch.start": {Run: func(ctx context.Context, id string, r runtime.Rule, e graph.Event) (runtime.Undo, error) {
			if w.history != nil {
				return nil, errors.New("history already active")
			}
			var scope Scope
			if err := json.Unmarshal([]byte(r.Args), &scope); err != nil {
				return nil, err
			}
			if len(scope.Cells) != 0 || scope.AllLocalStorage {
				return nil, errors.New("mod branches require explicit browser watches")
			}
			if _, err := w.historyCommand(ctx, "branch.list", Request{Scope: scope}); err != nil {
				return nil, err
			}
			w.owners["branch"] = id
			return func(ctx context.Context) error {
				if w.history != nil {
					if err := w.history.Reset(ctx); err != nil {
						return err
					}
				}
				w.history = nil
				delete(w.owners, "branch")
				return nil
			}, nil
		}},
		"replay.serve": {Run: func(ctx context.Context, id string, r runtime.Rule, e graph.Event) (runtime.Undo, error) {
			return w.installResource(ctx, id, "replay", Request{Config: json.RawMessage(r.Args)})
		}},
		"graft.attach": {Run: func(ctx context.Context, id string, r runtime.Rule, e graph.Event) (runtime.Undo, error) {
			if w.owners["layer"] != id {
				return nil, errors.New("graft requires a mod-owned overlay")
			}
			return w.installResource(ctx, id, "graft", Request{PID: uint32(w.session.PID), Source: w.installSource, Config: json.RawMessage(r.Args)})
		}},
		"relay.serve": {Run: func(ctx context.Context, id string, r runtime.Rule, e graph.Event) (runtime.Undo, error) {
			return w.installResource(ctx, id, "relay", Request{Config: raw(RelayConfig{Addr: "127.0.0.1:0", Token: rand.Text() + rand.Text()})})
		}},
	}
}

func (w *workspace) observe(format string, data []byte) {
	if s := w.host.studio.Load(); s != nil && len(data) <= 48<<10 {
		s.Publish(studio.Event{Kind: "wire", Target: w.id, Name: format, Data: raw(map[string]any{"format": format, "base64": data})})
	}
	_ = w.publish(w.ctx, "wire."+format, raw(map[string]any{"format": format, "bytes": len(data)}))
}

func (w *workspace) deep(ctx context.Context, req modpkg.DeepRequest) error {
	key := [2]string{req.Name, req.Tab}
	ref := w.references[key]
	if ref == nil {
		if len(w.references) >= 64 {
			return errors.New("anchor baseline limit reached")
		}
		ref = new(modpkg.Reference)
	}
	evaluate := func(ctx context.Context, expr string) (json.RawMessage, error) {
		if w.managed != nil {
			return w.managed.Eval(ctx, req.Tab, expr)
		}
		if err := w.attachPage(ctx, req.Tab); err != nil {
			return nil, err
		}
		if w.page == nil {
			return nil, errors.New("deep heal requires a connected page")
		}
		w.pagePinned = true
		return w.page.Eval(ctx, expr)
	}
	if err := ref.Compare(ctx, evaluate, req.Anchors, req.Checks); err != nil {
		return err
	}
	w.references[key] = ref
	return nil
}
