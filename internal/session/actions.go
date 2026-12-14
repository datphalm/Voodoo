package session

import (
	"context"
	"errors"
	"fmt"

	"voodoo/internal/graph"
	"voodoo/internal/layer"
	"voodoo/internal/runtime"
	"voodoo/internal/shader"
)

// Bind under the session lock. Event workers only touch their captured
// resources, and drain completes before the host releases those resources.
func (w *workspace) bindAction(ctx context.Context, id string, r runtime.Rule) (runtime.RunAction, runtime.Undo, error) {
	arg, err := runtime.DecodeAction(r, id)
	if err != nil {
		return nil, nil, err
	}
	switch a := arg.(type) {
	case string:
		if w.page == nil || w.id == "local" {
			return nil, nil, errors.New("bus delivery requires a pinned page")
		}
		p := w.page
		receiver := "window.__voodoo?.mods?.get(" + string(raw(id)) + ")?.receive?.(" + string(raw(a)) + ","
		return func(ctx context.Context, _ string, _ runtime.Rule, e graph.Event) (runtime.Undo, error) {
			if len(e.Data) == 0 || len(e.Data) > 64<<10 {
				return nil, errors.New("expected a bounded bus payload")
			}
			_, err := p.Eval(ctx, receiver+"JSON.parse("+string(raw(string(e.Data)))+"))")
			return nil, err
		}, nil, nil
	case runtime.UIAAction:
		if w.uiGrant != id || w.uiOpts.PID == 0 && w.uiOpts.HWND == 0 {
			return nil, nil, fmt.Errorf("authorize this UIA scope with uia query --pid PID --allow-mod %s", id)
		}
		p, err := w.writer(ctx, w.uiOpts.PID, w.uiOpts.HWND)
		if err != nil {
			return nil, nil, err
		}
		req := Request{Node: a.Node, Selector: a.Selector}
		if a.Value != nil {
			req.Value = raw(*a.Value)
		}
		return func(ctx context.Context, _ string, _ runtime.Rule, _ graph.Event) (runtime.Undo, error) {
			effect, err := w.invokeUIA(ctx, p, "uia."+a.Action, req)
			if effect.UndoID == "" {
				return nil, err
			}
			return func(ctx context.Context) error { return p.Rollback(ctx, effect.UndoID) }, err
		}, nil, nil
	case runtime.GhostAction:
		if w.page == nil {
			return nil, nil, errors.New("input needs an attached browser tab")
		}
		d := w.page.Input()
		return func(ctx context.Context, _ string, _ runtime.Rule, _ graph.Event) (runtime.Undo, error) {
			switch a.Action {
			case "key":
				return nil, d.Key(ctx, a.Name)
			case "text":
				return nil, d.Text(ctx, a.Name)
			default:
				return nil, d.Click(ctx, a.X, a.Y)
			}
		}, nil, nil
	case runtime.LayerAction:
		pid := w.session.PID
		hwnd := uintptr(0)
		if pid == 0 {
			pid = int(w.uiOpts.PID)
			hwnd = w.uiOpts.HWND
		}
		if hwnd == 0 {
			if pid == 0 {
				return nil, nil, errors.New("layer needs an attached target window")
			}
			hwnd, err = layer.WindowForPID(pid)
			if err != nil {
				return nil, nil, err
			}
		}
		key := "layer/" + id + "/" + r.Name
		if err := w.track(ctx, key); err != nil {
			return nil, nil, err
		}
		var overlay *layer.Overlay
		return func(ctx context.Context, _ string, _ runtime.Rule, e graph.Event) (runtime.Undo, error) {
				text := a.Text
				if text == "$data" && len(e.Data) > 0 {
					text = string(e.Data)
				}
				if overlay != nil {
					return nil, overlay.SetText(text)
				}
				if err := ctx.Err(); err != nil {
					return nil, err
				}
				var err error
				overlay, err = layer.Attach(w.ctx, hwnd, layer.Options{Text: text, Width: a.Width, Height: a.Height, Opacity: a.Opacity})
				return nil, err
			}, func(context.Context) error {
				if overlay != nil {
					if err := overlay.Close(); err != nil {
						return err
					}
					overlay = nil
				}
				return w.discharge(key)
			}, nil
	case shader.ShaderPatch:
		if _, err := w.shaderCommand(ctx, "shader.install", Request{}); err != nil {
			return nil, nil, err
		}
		instrument := w.shader
		a.Mod = "@rule/" + id + "/" + r.Name
		w.shaderRules++
		return func(ctx context.Context, _ string, _ runtime.Rule, _ graph.Event) (runtime.Undo, error) {
				return nil, instrument.Apply(ctx, a)
			}, func(ctx context.Context) error {
				return w.releaseShader(ctx, a.Mod)
			}, nil
	}
	return nil, nil, errors.ErrUnsupported
}

func (w *workspace) releaseShader(ctx context.Context, owner string) error {
	if err := w.shader.Undo(ctx, owner); err != nil {
		return err
	}
	if w.shaderRules == 1 && !w.shaderPinned {
		if _, err := w.shaderCommand(ctx, "shader.undo", Request{}); err != nil {
			return err
		}
	}
	w.shaderRules--
	return nil
}
