package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/diff"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/studio"
	"voodoo/internal/target"
	"voodoo/internal/uia"
	"voodoo/internal/vdp"
	"voodoo/internal/wish"
)

type Request struct {
	Target     string             `json:"target,omitempty"`
	Tab        string             `json:"tab,omitempty"`
	Action     string             `json:"action,omitempty"`
	Name       string             `json:"name,omitempty"`
	From       string             `json:"from,omitempty"`
	To         string             `json:"to,omitempty"`
	Selector   string             `json:"selector,omitempty"`
	Kind       graph.ProviderKind `json:"kind,omitempty"`
	Provider   string             `json:"provider,omitempty"`
	Attrs      graph.AttributeMap `json:"attributes,omitempty"`
	Node       graph.NodeID       `json:"node,omitempty"`
	Value      json.RawMessage    `json:"value,omitempty"`
	Expected   *uint64            `json:"expected,omitempty"`
	Config     json.RawMessage    `json:"config,omitempty"`
	Scope      Scope              `json:"scope,omitzero"`
	Port       int                `json:"port,omitempty"`
	PID        uint32             `json:"pid,omitempty"`
	HWND       uintptr            `json:"hwnd,omitempty"`
	Source     uintptr            `json:"source,omitempty"`
	DurationMS int                `json:"duration_ms,omitempty"`
	Limit      int                `json:"limit,omitempty"`
}

type Scope struct {
	diff.Browser
	Cells []graph.CellRef `json:"cells,omitempty"`
}

func (h *host) run(ctx context.Context, op string, b json.RawMessage) (any, error) {
	if op == "mcp.event" {
		var e studio.Event
		if err := json.Unmarshal(b, &e); err != nil {
			return nil, err
		}
		e.Kind = "mcp"
		if s := h.studio.Load(); s != nil {
			s.Publish(e)
		}
		return true, nil
	}
	var r Request
	if err := json.Unmarshal(b, &r); err != nil {
		return nil, err
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.clearing {
		return nil, errors.New("session host closed")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	switch op {
	case "watch.start", "watch.status", "watch.remove", "watch.stop":
		return h.watchCommand(ctx, op, r)
	case "top":
		return h.dashboard(), nil
	case "studio.start", "studio.stop", "studio.status":
		return h.studioCommand(op, r.Port)
	case "apply":
		var req cdp.InstallRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return nil, err
		}
		key := target.SessionKey(req.Record.AppID, req.Record.Isolated)
		if h.watching(key, req.Record.ModID) {
			return nil, errors.New("remove the watched mod before replacing it")
		}
		w, err := h.workspace(key)
		if err != nil {
			return nil, err
		}
		result, err := w.apply(ctx, req)
		if err != nil && len(w.packages) == 0 && w.managed != nil {
			_, closeErr := w.managed.Close()
			err = errors.Join(err, closeErr)
			w.managed = nil
			err = errors.Join(err, w.unpinPage())
		}
		return result, err
	case "undo.all":
		count, err := h.clear()
		return map[string]int{"pages": count}, err
	case "undo.target":
		if err := h.stopWatch(r.Target); err != nil {
			return nil, err
		}
		w := h.work[r.Target]
		if w == nil {
			return target.UndoResult{}, nil
		}
		n, err := h.release(w)
		return target.UndoResult{AppID: w.session.AppID, Isolated: w.session.Isolated, CDPRestoredPages: n}, err
	case "undo.mod":
		return h.undoMod(ctx, r.Target, r.Name)
	case "undo.handle":
		w := h.work["local"]
		if w == nil || r.Target != "local" || !IsUndoHandle(r.Name) {
			return nil, errDriverHandle
		}
		mod := w.driverMods[r.Name]
		if mod == nil || w.vdp[mod.provider] != mod.client {
			return nil, errDriverHandle
		}
		select {
		case <-mod.client.Done():
			return nil, errDriverHandle
		default:
		}
		return h.undoMod(ctx, w.id, mod.id)
	case "targets":
		return h.targets(), nil
	}
	if op == "diff.drop" || op == "diff.compare" {
		key := r.Target
		if key == "" {
			key = "local"
		}
		w := h.work[key]
		if w == nil {
			return nil, errors.New("no snapshots for target")
		}
		return w.historyCommand(ctx, op, r)
	}
	w, err := h.workspace(r.Target)
	if err != nil {
		return nil, err
	}
	history := strings.HasPrefix(op, "branch.") || op == "diff.capture"
	if op == "trace.start" || strings.HasPrefix(op, "shader.") || strings.HasPrefix(op, "graph.") || history || strings.HasPrefix(op, "wish.") || op == "expose.start" || op == "ghost.cdp" {
		if err := w.attachPage(ctx, r.Tab); err != nil {
			return nil, err
		}
		// A mod-owned history is released with the mod, including its observer.
		if !history || w.owners["branch"] == "" {
			w.pagePinned = true
		}
	}
	switch op {
	case "trace.start", "trace.snapshot", "trace.stop":
		return w.traceCommand(ctx, op, r)
	case "shader.inspect", "shader.install", "shader.patch", "shader.undo":
		if op == "shader.undo" && r.Name == "" && w.shaderRules != 0 {
			return nil, errors.New("undo active shader mods before detaching")
		}
		if (op == "shader.patch" || op == "shader.undo") && strings.HasPrefix(r.Name, "@rule/") {
			return nil, errors.New("reserved shader owner")
		}
		out, err := w.shaderCommand(ctx, op, r)
		if err == nil && (op != "shader.undo" || r.Name == "") {
			w.shaderPinned = op != "shader.undo"
		}
		return out, err
	case "uia.invoke", "uia.set-value", "uia.toggle", "uia.select", "uia.remove-from-selection":
		return w.control(ctx, op, r)
	case "heal.deep":
		var req modpkg.DeepRequest
		if err := json.Unmarshal(b, &req); err != nil {
			return nil, err
		}
		if err := w.deep(ctx, req); err != nil {
			return nil, err
		}
		return req.Checks, nil
	case "intercepts":
		if w.managed == nil {
			return nil, errors.New("no active intercepts")
		}
		return w.managed.Intercepts(ctx, r.Action, r.Name)
	case "mods":
		return w.mods.Mods(), nil
	case "graph.watch":
		h.mu.Unlock()
		defer h.mu.Lock()
		return w.watch(ctx, r)
	case "graph.query":
		return w.graph.Query(ctx, r.filter())
	case "graph.read":
		return w.graph.Read(ctx, graph.CellRef{Node: r.Node, Name: r.Name})
	case "graph.write", "graph.invoke":
		var e graph.Effect
		if op == "graph.write" {
			if len(r.Value) == 0 {
				return nil, errors.New("missing JSON value")
			}
			e, err = w.graph.Write(ctx, graph.Write{Cell: graph.CellRef{Node: r.Node, Name: r.Name}, Value: r.Value, Expected: r.Expected})
		} else {
			e, err = w.graph.Invoke(ctx, graph.Action{Node: r.Node, Name: r.Name, Args: r.Value})
		}
		// Page and VDP unwind their own journals on close, including any
		// interleaved writes made by branch checkout or rewind.
		e.UndoID = ""
		if err == nil {
			w.recordMutation(ctx, op, r)
		}
		return e, err
	case "vdp.connect", "vdp.list", "vdp.disconnect":
		return w.driverCommand(ctx, op, r)
	case "driver.apply":
		return w.applyLocalDriver(ctx, r)
	case "native.tool":
		return w.nativeTool(ctx, r)
	case "native.apply":
		return w.applyNative(ctx, r)
	case "uia.commands":
		return w.startCommands(ctx, r)
	case "uia.tree", "uia.query":
		opts := uia.Options{PID: r.PID, HWND: r.HWND, Limit: r.Limit}
		if len(r.Config) > 0 {
			if err := json.Unmarshal(r.Config, &opts); err != nil {
				return nil, err
			}
		}
		if opts.PID != r.PID || opts.HWND != r.HWND {
			return nil, errors.New("UIA configuration cannot change the selected PID or HWND")
		}
		if opts.PID == 0 && opts.HWND == 0 && w.session.PID != 0 {
			opts.PID = uint32(w.session.PID)
		}
		if r.Action == "values" {
			if r.PID == 0 && r.HWND == 0 {
				return nil, errors.New("reading UIA values requires an explicit PID or HWND")
			}
			opts.ReadValues = true
		}
		if r.Name != "" && (!graph.ValidProviderID(r.Name) || r.PID == 0 && r.HWND == 0) {
			return nil, errors.New("UIA mod authorization requires a named mod and explicit PID or HWND")
		}
		if err := w.ui(ctx, opts); err != nil {
			return nil, err
		}
		r.Kind = graph.UIA
		nodes, err := w.graph.Query(ctx, r.filter())
		if err == nil && r.Name != "" {
			w.uiGrant = r.Name
		}
		return nodes, err
	case "wish.compile":
		var spec wish.Spec
		if err := json.Unmarshal(r.Config, &spec); err != nil {
			return nil, err
		}
		var p graph.GraphProvider = w.graph
		if spec.Snapshot != nil || spec.Diff != nil {
			p = nil
		}
		bundle, err := wish.Compile(ctx, spec, p)
		if err != nil {
			return nil, err
		}
		return map[string]string{"manifest": string(bundle.Manifest)}, nil
	case "wish.verify":
		var manifest string
		if err := json.Unmarshal(r.Value, &manifest); err != nil {
			return nil, err
		}
		if err := wish.Verify(ctx, []byte(manifest), w.graph, w.publish); err != nil {
			return nil, err
		}
		return map[string]bool{"verified": true}, nil
	case "diff.capture", "branch.list", "branch.fork", "branch.checkout", "branch.rewind", "branch.diff", "branch.merge", "branch.checkpoint":
		return w.historyCommand(ctx, op, r)
	default:
		return w.resource(ctx, op, r)
	}
}

func (r Request) filter() graph.Selector {
	return graph.Selector{CSS: r.Selector, Provider: r.Provider, Kind: r.Kind, Attributes: r.Attrs}
}

func (w *workspace) watch(ctx context.Context, r Request) ([]graph.Event, error) {
	if r.DurationMS == 0 {
		r.DurationMS = 5000
	}
	if r.Limit == 0 {
		r.Limit = 64
	}
	if r.DurationMS < 1 || r.DurationMS > 30000 || r.Limit < 1 || r.Limit > 256 {
		return nil, errors.New("watch limit 1..256 events and 1..30000 ms")
	}
	timer := time.NewTimer(time.Duration(r.DurationMS) * time.Millisecond)
	defer timer.Stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ch, err := w.graph.Subscribe(ctx, graph.Subscription{Selector: r.filter()})
	if err != nil {
		return nil, err
	}
	out := make([]graph.Event, 0)
	size := 0
	for len(out) < r.Limit {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return out, nil
		case ev, ok := <-ch:
			if !ok {
				return out, nil
			}
			size += len(raw(ev))
			if size > 8<<20 {
				return nil, errors.New("watch events exceed 8 MiB")
			}
			out = append(out, ev)
		}
	}
	return out, nil
}

func (w *workspace) ui(ctx context.Context, opts uia.Options) error {
	if opts.ID != "" && opts.ID != "uia" {
		return errors.New("unexpected UIA provider ID")
	}
	if slices.Contains(w.graph.Providers(), "uia") {
		if w.uiOpts == opts {
			return nil
		}
		if w.owners["uia"] != "" {
			return errors.New("cannot change a mod-owned UIA scope")
		}
		if err := w.graph.Unregister("uia"); err != nil {
			return err
		}
	}
	p, err := uia.New(ctx, opts)
	if err != nil {
		return err
	}
	if err = w.graph.Register(p); err != nil {
		p.Close()
		return err
	}
	w.uiOpts = opts
	w.uiGrant = ""
	return nil
}

type DriverRequest struct {
	Command string    `json:"command,omitempty"`
	Args    []string  `json:"args,omitempty"`
	Pipe    string    `json:"pipe,omitempty"`
	Hello   vdp.Hello `json:"hello,omitzero"`
}

func (w *workspace) driverWatched(id string) bool {
	return w.history != nil && slices.ContainsFunc(w.historyScope.Cells, func(cell graph.CellRef) bool {
		return strings.HasPrefix(string(cell.Node), id+"/")
	})
}

func (w *workspace) driverCommand(ctx context.Context, op string, r Request) (any, error) {
	switch op {
	case "vdp.connect":
		if len(w.vdp) >= 16 {
			return nil, errors.New("driver limit reached")
		}
		var d DriverRequest
		if err := json.Unmarshal(r.Config, &d); err != nil {
			return nil, err
		}
		var c *vdp.Client
		var err error
		var scanner bool
		switch {
		case d.Pipe != "" && d.Command == "":
			c, err = vdp.DialPipe(ctx, d.Pipe, d.Hello)
		case d.Command != "" && d.Pipe == "":
			// Only the pinned native driver in the host's installation may
			// service scanner tools. A self-asserted provider ID is insufficient.
			if w.id == "local" && len(d.Args) == 0 && isNativeCommand(d.Command) {
				if path, release, e := trustedDriver("native", "native"); e == nil {
					defer release()
					scanner = d.Command == path
				}
			}
			c, err = vdp.StartOwned(ctx, journal.Default(), d.Command, d.Args...)
		default:
			return nil, errors.New("select one stdio command or named pipe")
		}
		if err != nil {
			return nil, err
		}
		if err := w.registerDriver(ctx, c, d.Pipe != ""); err != nil {
			return nil, err
		}
		if scanner && c.ID() == "native" {
			w.scanner = nativeScanner{client: c}
		}
		return c.Welcome(), nil
	case "vdp.disconnect":
		if w.vdp[r.Name] == nil {
			return nil, errors.New("driver not connected")
		}
		if w.driverWatched(r.Name) {
			return nil, errors.New("driver is watched by active branch history, undo the session first")
		}
		return map[string]string{"disconnected": r.Name}, w.releaseDriver(w.vdp[r.Name])
	}
	out := make([]vdp.Welcome, 0, len(w.vdp))
	for _, id := range slices.Sorted(maps.Keys(w.vdp)) {
		out = append(out, w.vdp[id].Welcome())
	}
	return out, nil
}

// registerDriver takes ownership of c, including on failure.
func (w *workspace) registerDriver(ctx context.Context, c *vdp.Client, pipe bool) error {
	id := c.ID()
	if id == "uia" || id == "cdp" || id == "registry" || w.vdp[id] != nil {
		return errors.Join(errors.New("reserved or duplicate provider ID"), c.Close())
	}
	if w.driverWatched(id) {
		return errors.Join(errors.New("driver identity belongs to active branch history, undo the session first"), c.Close())
	}
	if pipe {
		if err := w.track(ctx, "pipe/"+id); err != nil {
			return errors.Join(err, c.Close())
		}
	}
	if err := w.graph.Register(c); err != nil {
		if pipe {
			err = errors.Join(err, w.discharge("pipe/"+id))
		}
		return errors.Join(err, c.Close())
	}
	w.vdp[id] = c
	w.host.wg.Go(func() {
		select {
		case <-w.ctx.Done():
			return
		case <-c.Done():
		}
		w.host.mu.Lock()
		defer w.host.mu.Unlock()
		if w.vdp[id] == c && w.ctx.Err() == nil {
			if err := w.releaseDriver(c); err != nil {
				w.report(err)
			}
		}
	})
	return nil
}

func (w *workspace) releaseDriver(c *vdp.Client) error {
	for _, mod := range w.driverMods {
		if mod.client == c {
			return w.mods.UndoMod(mod.id)
		}
	}
	return w.disconnect(c.ID())
}

func (w *workspace) disconnect(id string) error {
	if id == "native" {
		w.scanner = nativeScanner{}
	}
	delete(w.vdp, id)
	return errors.Join(w.graph.Unregister(id), w.discharge("pipe/"+id))
}

func (h *host) undoMod(ctx context.Context, key, id string) (any, error) {
	if id == "" {
		return nil, errors.New("missing mod ID")
	}
	var restored []string
	for _, name := range slices.Sorted(maps.Keys(h.watches)) {
		if key != "" && key != name || !h.watching(name, id) {
			continue
		}
		if err := h.removeWatched(ctx, name, id); err != nil {
			return nil, err
		}
		restored = append(restored, name)
	}
	for _, name := range slices.Sorted(maps.Keys(h.work)) {
		w := h.work[name]
		if key != "" && key != name {
			continue
		}
		if w.packages[id] == nil {
			if !slices.ContainsFunc(w.mods.Mods(), func(m runtime.ModMeta) bool { return m.ID == id }) {
				continue
			}
			for _, mod := range w.driverMods {
				if mod.id == id && w.driverWatched(mod.provider) {
					return nil, errors.New("driver is watched by active branch history, undo the session first")
				}
			}
			if err := w.mods.UndoMod(id); err != nil {
				return nil, err
			}
		} else if err := w.remove(ctx, id); err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		restored = append(restored, name)
	}
	if len(restored) == 0 {
		return nil, fmt.Errorf("mod %q is not active", id)
	}
	return map[string]any{"mod": id, "restored": restored}, nil
}
