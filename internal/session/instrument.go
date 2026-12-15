package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/shader"
	"voodoo/internal/trace"
	"voodoo/internal/uia"
)

func (w *workspace) traceCommand(ctx context.Context, op string, r Request) (any, error) {
	rec := w.recorder.Load()
	if op == "trace.start" {
		if rec != nil {
			return nil, errors.New("a trace is already recording")
		}
		var filter trace.TraceFilter
		if len(r.Config) > 0 {
			if err := json.Unmarshal(r.Config, &filter); err != nil {
				return nil, err
			}
		}
		next, err := trace.New(w.id, filter)
		if err != nil {
			return nil, err
		}
		if w.page != nil {
			id, err := cdp.ClaimPage(ctx, w.session, w.page.Target.ID, "trace", next.Binding())
			if err != nil {
				return nil, errors.Join(err, next.Close())
			}
			w.claims["trace"] = id
			if err = next.Attach(ctx, w.session.BrowserWSURL, w.page.Target.ID); err != nil {
				return nil, errors.Join(err, next.Close(), w.discharge("trace"))
			}
		}
		w.lastTrace = nil
		w.recorder.Store(next)
		return map[string]any{"recording": true, "target": w.id}, nil
	}
	if rec == nil {
		return nil, errors.New("no active trace")
	}
	if op == "trace.stop" {
		if err := w.stopTrace(); err != nil {
			return nil, err
		}
	}
	snap := rec.Snapshot()
	if op == "trace.stop" {
		w.lastTrace = &snap
	}
	return snap, nil
}

func (w *workspace) stopTrace() error {
	if rec := w.recorder.Swap(nil); rec != nil {
		if err := rec.Close(); err != nil {
			return err
		}
	}
	return w.discharge("trace")
}

func (w *workspace) shaderCommand(ctx context.Context, op string, r Request) (any, error) {
	if w.page == nil {
		return nil, errors.New("shader requires an attached page")
	}
	if op == "shader.undo" {
		if w.shader != nil {
			if err := w.shader.Undo(ctx, r.Name); err != nil {
				return nil, err
			}
			if r.Name == "" {
				w.shader = nil
				return true, w.discharge("shader")
			}
		}
		return true, nil
	}
	var patch shader.ShaderPatch
	if op == "shader.patch" {
		if err := json.Unmarshal(r.Config, &patch); err != nil {
			return nil, err
		}
		if strings.HasPrefix(patch.Mod, "@rule/") {
			return nil, errors.New("reserved shader owner")
		}
		if err := shader.ValidatePatch(patch); err != nil {
			return nil, err
		}
	}
	if w.shader == nil {
		p := w.page
		id, err := cdp.ClaimPage(ctx, w.session, p.Target.ID, "shader", "")
		if err != nil {
			return nil, err
		}
		w.claims["shader"] = id
		w.shader = &shader.ShaderInstrumentor{Eval: p.Eval, AddInit: p.AddInit, RemoveInit: p.RemoveInit, Call: p.Call}
		if err := w.shader.Install(ctx); err != nil {
			cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
			_, closeErr := w.shaderCommand(cleanup, "shader.undo", Request{})
			return nil, errors.Join(err, closeErr)
		}
	}
	switch op {
	case "shader.install":
		if r.Action == "reload" {
			return true, w.page.Call(ctx, "Page.reload", nil, nil)
		}
		return true, nil
	case "shader.inspect":
		return w.shader.Inspect(ctx)
	case "shader.patch":
		return true, w.shader.Apply(ctx, patch)
	default:
		return nil, errors.ErrUnsupported
	}
}

// A writer stays private to explicit UIA operations. Neither a Graph query,
// an Expose client nor a mod can inherit the user's native write authority.
func (w *workspace) control(ctx context.Context, op string, r Request) (graph.Effect, error) {
	if r.PID == 0 && r.HWND == 0 {
		return graph.Effect{}, errors.New("UIA actions require an explicit PID or HWND")
	}
	if (r.Node == "") == (r.Selector == "") {
		return graph.Effect{}, errors.New("supply either a UIA node ID or one selector")
	}
	p, err := w.writer(ctx, r.PID, r.HWND)
	if err != nil {
		return graph.Effect{}, err
	}
	return w.invokeUIA(ctx, p, op, r)
}

func (w *workspace) writer(ctx context.Context, pid uint32, hwnd uintptr) (*uia.Provider, error) {
	key := [2]uintptr{uintptr(pid), hwnd}
	p := w.writers[key]
	if p == nil {
		if len(w.writers) >= 16 {
			return nil, errors.New("too many UIA write scopes")
		}
		wal := journal.Default()
		opts := uia.Options{PID: pid, HWND: hwnd, Depth: 12, Limit: 1024, AllowWrite: true, Journal: &uia.Journal{
			Claim: func(ctx context.Context, rec uia.Receipt) error {
				return wal.Claim(ctx, journal.ResourceClaim{ID: rec.ID, Kind: "uia", PID: int(rec.PID), Target: w.id, Receipt: raw(rec)})
			},
			Release: wal.Release,
		}}
		var err error
		if p, err = uia.New(ctx, opts); err != nil {
			return nil, err
		}
		w.writers[key] = p
	}
	return p, nil
}

func (w *workspace) invokeUIA(ctx context.Context, p *uia.Provider, op string, r Request) (graph.Effect, error) {
	node := graph.NodeID(strings.TrimPrefix(string(r.Node), "uia/"))
	if r.Selector != "" {
		nodes, err := p.Query(ctx, graph.Selector{CSS: r.Selector})
		if err != nil {
			return graph.Effect{}, err
		}
		if len(nodes) != 1 {
			return graph.Effect{}, fmt.Errorf("UIA selector matched %d nodes, expected exactly one", len(nodes))
		}
		node = nodes[0].ID
	}
	name := strings.TrimPrefix(op, "uia.")
	effect, err := p.Invoke(ctx, graph.Action{Node: node, Name: name, Args: r.Value})
	if err == nil {
		w.record(graph.Event{Topic: "uia." + name, Node: "uia/" + node})
	}
	return effect, err
}

func (w *workspace) recordMutation(ctx context.Context, op string, r Request) {
	rec := w.recorder.Load()
	if rec == nil {
		return
	}
	id, _, _ := strings.Cut(string(r.Node), "/")
	nodes, err := w.graph.Query(ctx, graph.Selector{Provider: id})
	if err != nil {
		return
	}
	for _, node := range nodes {
		if node.ID == r.Node {
			rec.Mutation(node, op, r.Name, r.Value)
			return
		}
	}
}
