package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"voodoo/internal/branch"
	"voodoo/internal/diff"
	"voodoo/internal/graph"
)

func (s Scope) browser() bool {
	return len(s.Globals)+len(s.LocalStorage)+len(s.WASM)+len(s.IndexedDB) > 0 || s.AllLocalStorage
}

func (w *workspace) hooks(scope Scope) (branch.Hooks, error) {
	b := scope.Browser
	sources := diff.Sources{
		Graph: func(ctx context.Context) ([]graph.Node, error) { return w.graph.Query(ctx, graph.Selector{}) },
		Bus: func(context.Context) ([]graph.Event, error) {
			w.eventMu.Lock()
			defer w.eventMu.Unlock()
			return slices.Clone(w.trace), nil
		},
	}
	browser := scope.browser()
	if browser {
		if w.page == nil {
			return branch.Hooks{}, errors.New("browser watches require a connected page")
		}
		b.Eval = w.page.Eval
		sources.Browser = b.Capture
	}
	if len(scope.Cells) > 0 {
		sources.VDP = func(ctx context.Context) (map[string]json.RawMessage, error) {
			return diff.CaptureCells(ctx, w.graph, scope.Cells)
		}
	}
	return branch.Hooks{
		ReadOnly: []diff.Layer{diff.Graph, diff.Bus},
		Capture:  func(ctx context.Context) (diff.Snapshot, error) { return diff.Capture(ctx, sources) },
		Restore: func(ctx context.Context, s diff.Snapshot) error {
			if browser {
				if err := b.Restore(ctx, s); err != nil {
					return err
				}
			}
			if len(s[diff.VDP]) > 0 {
				return diff.RestoreCells(ctx, w.graph, s[diff.VDP])
			}
			return nil
		},
	}, nil
}

func (w *workspace) historyCommand(ctx context.Context, op string, r Request) (any, error) {
	switch op {
	case "diff.capture":
		if r.Name == "" || len(r.Name) > 128 {
			return nil, errors.New("supply a snapshot name")
		}
		hooks, err := w.hooks(r.Scope)
		if err != nil {
			return nil, err
		}
		if _, exists := w.snapshots[r.Name]; !exists && len(w.snapshots) >= 16 {
			return nil, errors.New("snapshot limit reached")
		}
		s, err := hooks.Capture(ctx)
		if err != nil {
			return nil, err
		}
		w.snapshots[r.Name] = s
		counts := make(map[diff.Layer]int)
		for layer, values := range s {
			counts[layer] = len(values)
		}
		return map[string]any{"snapshot": r.Name, "layers": counts}, nil
	case "diff.drop":
		if _, ok := w.snapshots[r.Name]; !ok {
			return nil, errors.New("unknown snapshot")
		}
		delete(w.snapshots, r.Name)
		return map[string]string{"dropped": r.Name}, nil
	case "diff.compare":
		a, aok := w.snapshots[r.From]
		b, bok := w.snapshots[r.To]
		if !aok || !bok {
			return nil, errors.New("unknown snapshot, capture both states first")
		}
		return diff.Compare(a, b), nil
	}
	if w.history == nil {
		hooks, err := w.hooks(r.Scope)
		if err != nil {
			return nil, err
		}
		d, err := branch.New(ctx, hooks)
		if err != nil {
			return nil, err
		}
		w.history = d
		w.historyScope = r.Scope
	} else if r.Scope.browser() || len(r.Scope.Cells) != 0 {
		return nil, errors.New("watch scope is fixed when branch history is initialized")
	}
	d := w.history
	var err error
	switch op {
	case "branch.list":
	case "branch.fork":
		err = d.Fork(ctx, r.Name)
	case "branch.checkout":
		err = d.Checkout(ctx, r.Name)
	case "branch.rewind":
		err = d.Rewind(ctx)
	case "branch.merge":
		err = d.Merge(ctx, r.Name)
	case "branch.checkpoint":
		err = d.Checkpoint(ctx)
	case "branch.diff":
		if err = d.Checkpoint(ctx); err != nil {
			return nil, err
		}
		return d.Diff(r.From, r.To)
	default:
		return nil, fmt.Errorf("unknown branch operation %q", op)
	}
	if err != nil {
		return nil, err
	}
	return d.List(), nil
}
