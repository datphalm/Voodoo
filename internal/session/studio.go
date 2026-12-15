package session

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/pkgmgr"
	"voodoo/internal/proto"
	"voodoo/internal/shader"
	"voodoo/internal/studio"
	"voodoo/internal/target"
	"voodoo/internal/trace"
	"voodoo/internal/wasm"
)

func (h *host) targets() []studio.Target {
	list := make(map[string]studio.Target)
	sessions := target.LoadSessions()
	var listeners map[int]int
	if len(sessions) > 0 {
		listeners = cdp.Listeners()
	}
	for key, s := range sessions {
		if s.PID > 0 && listeners[s.Port] == s.PID {
			list[key] = studio.Target{ID: key, Name: s.AppID, Kind: "cdp", PID: s.PID, Isolated: s.Isolated}
		}
	}
	for id, w := range h.work {
		if w.id == "local" && len(w.graph.Providers()) > 0 {
			list[id] = studio.Target{ID: id, Name: "Local providers", Kind: "graph"}
		}
		if t, ok := list[id]; ok && len(w.vdp) > 0 {
			t.Drivers = slices.Sorted(maps.Keys(w.vdp))
			list[id] = t
		}
	}
	out := make([]studio.Target, 0, len(list))
	for _, id := range slices.Sorted(maps.Keys(list)) {
		out = append(out, list[id])
	}
	return out
}

func (h *host) studioCommand(op string, port int) (any, error) {
	if op == "studio.stop" {
		if s := h.studio.Swap(nil); s != nil {
			h.mu.Unlock()
			err := s.Close()
			h.mu.Lock()
			if err != nil {
				return nil, err
			}
		}
		return map[string]bool{"running": false}, nil
	}
	s := h.studio.Load()
	if op == "studio.status" {
		if s == nil {
			return map[string]bool{"running": false}, nil
		}
		return map[string]any{"running": true, "url": s.URL}, nil
	}
	if s == nil {
		var err error
		s, err = studio.Start(h.ctx, port, h.backend())
		if err != nil {
			return nil, err
		}
		h.studio.Store(s)
	}
	return map[string]any{"running": true, "url": s.URL, "token": s.Token}, nil
}

// Give each rendered undo button a precondition without exposing the private
// rollback handle. A replacement installation may have exactly the same ID.
func studioInstance(handle string) string {
	sum := sha256.Sum256([]byte(handle))
	return hex.EncodeToString(sum[:16])
}

func (h *host) backend() studio.Backend {
	return studio.Backend{
		Command: h.studioAPI,
		Targets: func(ctx context.Context) ([]studio.Target, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.targets(), ctx.Err()
		},
		Graph: func(ctx context.Context, id string) ([]graph.Node, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.closed {
				return nil, errors.New("session closed")
			}
			w, err := h.workspace(id)
			if err != nil {
				return nil, err
			}
			if err := w.attachPage(ctx, ""); err != nil {
				return nil, err
			}
			nodes, err := w.graph.Query(ctx, graph.Selector{})
			if err != nil {
				return nil, err
			}
			return graph.PublicDriverNodes(nodes), nil
		},
		Branches: func(ctx context.Context, id string) ([]studio.Branch, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			out := []studio.Branch{}
			if w := h.work[id]; w != nil && w.history != nil {
				for _, b := range w.history.List() {
					branch := studio.Branch{Name: b.Name, Current: b.Current}
					if b.Parent != "" {
						branch.Parents = append(branch.Parents, b.Parent)
					}
					if b.MergedFrom != "" && b.MergedFrom != b.Parent {
						branch.Parents = append(branch.Parents, b.MergedFrom)
					}
					out = append(out, branch)
				}
			}
			return out, ctx.Err()
		},
		Checkout: func(ctx context.Context, id, name string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			w := h.work[id]
			if w == nil || w.history == nil {
				return errors.New("branch history unavailable")
			}
			return w.history.Checkout(ctx, name)
		},
		Mods: func(ctx context.Context, id string) ([]studio.Mod, error) {
			h.mu.Lock()
			defer h.mu.Unlock()
			out := []studio.Mod{}
			if w := h.work[id]; w != nil {
				for _, m := range w.mods.Mods() {
					item := studio.Mod{ID: m.ID, Name: m.Name, Version: m.Version, Priority: m.Priority, Capabilities: m.Capabilities}
					for handle, installed := range w.driverMods {
						if installed.id == m.ID && installed.client == w.vdp[installed.provider] {
							item.Driver, item.Backend = installed.provider, installed.backend
							item.Instance = studioInstance(handle)
							break
						}
					}
					out = append(out, item)
				}
			}
			return out, ctx.Err()
		},
		Undo: func(ctx context.Context, id, name string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			_, err := h.undoMod(ctx, id, name)
			return err
		},
		UndoDriver: func(ctx context.Context, id, name, instance string) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			w := h.work[id]
			if w == nil || h.closed || h.clearing {
				return errDriverHandle
			}
			for handle, installed := range w.driverMods {
				if installed.id == name && installed.client == w.vdp[installed.provider] && instance == studioInstance(handle) {
					if err := ctx.Err(); err != nil {
						return err
					}
					_, err := h.undoMod(ctx, id, name)
					return err
				}
			}
			return errDriverHandle
		},
		Inspect: func(ctx context.Context, format string, data []byte) (any, error) {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			return Inspect(format, "", data)
		},
	}
}

func Inspect(format, encoding string, data []byte) (any, error) {
	if format == "wasm" {
		return wasm.Inspect(data)
	}
	return proto.Decode(format, encoding, data)
}

// Studio accepts a closed vocabulary rather than forwarding arbitrary
// Sidecar operations or executable paths from the browser.
func (h *host) studioAPI(ctx context.Context, op, id string, data json.RawMessage) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(data) > 256<<10 || !json.Valid(data) {
		return nil, errors.New("invalid Studio request")
	}
	decode := func(v any) error {
		d := json.NewDecoder(bytes.NewReader(data))
		d.DisallowUnknownFields()
		return d.Decode(v)
	}
	r := Request{Target: id}
	switch op {
	case "blueprint.apply":
		var bp studio.Blueprint
		if err := decode(&bp); err != nil || id == "" || bp.Target != id {
			return nil, errors.New("select the blueprint target before applying")
		}
		manifest, err := studio.CompileBlueprint(data)
		if err != nil {
			return nil, err
		}
		m, err := modpkg.ParseManifest(manifest)
		if err != nil {
			return nil, err
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.closed || h.clearing {
			return nil, errors.New("session closed")
		}
		w, err := h.workspace(id)
		if err != nil {
			return nil, err
		}
		if w.mods.Len() >= 64 || h.watching(id, bp.ID) {
			return nil, errors.New("target full or blueprint ID already watched")
		}
		if err := w.mods.Preflight(m); err != nil {
			return nil, err
		}
		if err := w.attachPage(ctx, ""); err != nil {
			return nil, err
		}
		if err := w.installRules(ctx, m); err != nil {
			return nil, err
		}
		w.pagePinned = true
		return map[string]string{"id": bp.ID, "manifest": string(manifest)}, nil
	case "package.verify":
		var v struct{ Path string }
		if err := decode(&v); err != nil || v.Path == "" || strings.HasPrefix(v.Path, "gh:") || strings.HasPrefix(v.Path, `\\`) || strings.HasPrefix(v.Path, "//") {
			return nil, errors.New("select a local package")
		}
		return pkgmgr.Verify(ctx, pkgmgr.PackageRef{Source: v.Path})
	case "trace.start":
		var filter trace.TraceFilter
		if err := decode(&filter); err != nil {
			return nil, err
		}
		r.Config = data
	case "trace.snapshot", "trace.wish":
		var req struct{ Event uint64 }
		if err := decode(&req); err != nil {
			return nil, err
		}
		h.mu.Lock()
		var snap trace.TraceSession
		var on bool
		if w := h.work[id]; w != nil {
			if rec := w.recorder.Load(); rec != nil {
				on = true
				snap = rec.Snapshot()
			} else if w.lastTrace != nil {
				snap = *w.lastTrace
			}
		}
		h.mu.Unlock()
		if op == "trace.snapshot" {
			if snap.Events == nil {
				snap.Events = []trace.TraceEvent{}
				snap.Spans = []trace.CausalSpan{}
				snap.Target = id
			}
			return struct {
				Recording bool `json:"recording"`
				trace.TraceSession
			}{on, snap}, nil
		}
		bundle, err := trace.Compile(ctx, snap, "", "", req.Event)
		if err != nil {
			return nil, err
		}
		return map[string]string{"manifest": string(bundle.Manifest)}, nil
	case "trace.stop", "shader.inspect", "watch.status":
		if err := decode(&struct{}{}); err != nil {
			return nil, err
		}
	case "shader.install":
		var opts struct{ Reload bool }
		if err := decode(&opts); err != nil {
			return nil, err
		}
		if opts.Reload {
			r.Action = "reload"
		}
	case "shader.patch", "shader.undo":
		var owner string
		if op == "shader.patch" {
			var p shader.ShaderPatch
			if err := decode(&p); err != nil {
				return nil, err
			}
			owner = p.Mod
			r.Config = data
		} else {
			var v struct{ Name string }
			if err := decode(&v); err != nil {
				return nil, err
			}
			owner = v.Name
			r.Name = owner
		}
		if owner != "studio-lab" && !(strings.HasPrefix(owner, "studio-pass.") && len(owner) > 12 && len(owner) < 256) {
			return nil, errors.New("Studio may only edit its own patches")
		}
	case "uia.query":
		var scope struct {
			PID      uint32
			Selector string
		}
		if err := decode(&scope); err != nil || scope.PID == 0 {
			return nil, errors.New("select a UIA process")
		}
		r.PID, r.Selector = scope.PID, scope.Selector
	default:
		return nil, errors.ErrUnsupported
	}
	return h.run(ctx, op, raw(r))
}
