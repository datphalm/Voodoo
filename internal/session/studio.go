package session

import (
	"context"
	"errors"
	"maps"
	"slices"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/proto"
	"voodoo/internal/studio"
	"voodoo/internal/target"
	"voodoo/internal/wasm"
)

func (h *host) targets() []studio.Target {
	list := make(map[string]studio.Target)
	for key, s := range target.LoadSessions() {
		if s.PID > 0 && cdp.ListenerPID(s.Port) == s.PID {
			list[key] = studio.Target{ID: key, Name: s.AppID, Kind: "cdp", PID: s.PID, Isolated: s.Isolated}
		}
	}
	for id, w := range h.work {
		if w.id == "local" && len(w.graph.Providers()) > 0 {
			list[id] = studio.Target{ID: id, Name: "Local providers", Kind: "graph"}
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

func (h *host) backend() studio.Backend {
	return studio.Backend{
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
			return w.graph.Query(ctx, graph.Selector{})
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
					out = append(out, studio.Mod{ID: m.ID, Name: m.Name, Version: m.Version, Priority: m.Priority, Capabilities: m.Capabilities})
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
