package session

import (
	"context"
	"encoding/json"
	"errors"
	"slices"

	"voodoo/internal/coop"
	"voodoo/internal/graph"
	"voodoo/internal/layer"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
)

func (w *workspace) applyNative(ctx context.Context, r Request) (any, error) {
	if w.id != "local" || r.PID < 2 || r.From == "" || len(r.Config) > 8192 || w.mods.Len() >= 64 {
		return nil, errors.New("expected a local package and an authorized process")
	}
	if err := requireWindowsDesktop(); err != nil {
		return nil, err
	}
	if r.HWND == 0 {
		hwnd, err := layer.WindowForPID(int(r.PID))
		if err != nil {
			return nil, err
		}
		r.HWND = hwnd
	}
	if windowPID(r.HWND) != r.PID {
		return nil, errors.New("target HWND is outside the selected process")
	}
	pkg, err := modpkg.Load(ctx, r.From, nil)
	if err != nil {
		return nil, err
	}
	if err := pkg.Validate(r.Action == "locked"); err != nil {
		return nil, err
	}
	m := pkg.Manifest
	id := m.Mod.ID
	if id != r.Name || m.Mod.Schema != 3 || !slices.Contains(m.Mod.Targets, "local") || pkg.EntryPath != "" || m.Expose != nil || len(m.Drivers)+len(m.Intercepts) != 0 {
		return nil, errors.New("expected a local declarative manifest without page or driver entries")
	}
	var graft, sync bool
	for _, rule := range m.Rules {
		switch rule.Action {
		case "graft.attach":
			graft = true
		case "room.sync":
			sync = true
		case "uia.attach", "relay.serve", "bus.publish", "graph.write", "graph.invoke", "layer", "uia.action":
		default:
			return nil, errors.New("action unavailable for a local window")
		}
	}
	if (r.Source != 0) != graft || graft && (r.HWND == r.Source || windowPID(r.Source) == 0) {
		return nil, errors.New("graft needs a distinct, explicit source window")
	}
	if sync && r.Action != "locked" && (m.Lock == nil || !m.Lock.Required) {
		return nil, errors.New("room.sync requires a verified lock")
	}
	if len(r.Config) > 0 && !sync {
		return nil, errors.New("room credentials need room.sync")
	}
	var hooks []runtime.Hook
	if a := m.Layer; a != nil {
		if a.Target != "" && a.Target != "self" {
			return nil, errors.New("layer must track the selected window")
		}
		hooks = append(hooks, w.resourceHook(id, "layer", "layer", Request{PID: r.PID, HWND: r.HWND, Config: layerSettings(m)}))
	}
	w.native = &r
	w.installSource = r.Source
	defer func() { w.native = nil; w.installSource = 0 }()
	if err := w.installRules(ctx, m, hooks...); err != nil {
		return nil, err
	}
	return map[string]any{"mod": m.Mod, "pid": r.PID, "hwnd": r.HWND, "target": "local", "managed": true}, nil
}

func layerSettings(m runtime.Manifest) json.RawMessage {
	a := m.Layer
	return raw(map[string]any{"Width": a.Width, "Height": a.Height, "Opacity": a.Opacity, "Text": m.Mod.Name, "Frame": a.Frame, "Dock": a.Dock})
}

func (w *workspace) syncRoom(ctx context.Context, id string, rule runtime.Rule, _ graph.Event) (runtime.Undo, error) {
	r := w.native
	if r == nil || w.collaboration != nil || w.owners["relay"] != id || windowPID(r.HWND) != r.PID {
		return nil, errors.New("room.sync needs an authorized editor and a mod-owned room")
	}
	var args struct{ Name string }
	if err := json.Unmarshal([]byte(rule.Args), &args); err != nil {
		return nil, err
	}
	creds := w.credentials
	if len(r.Config) > 0 {
		var invite struct{ URL, Code, RoomToken string }
		if err := json.Unmarshal(r.Config, &invite); err != nil {
			return nil, err
		}
		creds = map[string]string{"url": invite.URL, "code": invite.Code, "roomToken": invite.RoomToken}
	}
	p, err := w.writer(ctx, r.PID, r.HWND)
	if err != nil {
		return nil, err
	}
	key := "layer/" + id
	if err := w.track(ctx, key); err != nil {
		return nil, err
	}
	peer, err := coop.Start(w.ctx, coop.Config{Writer: p, HWND: r.HWND, URL: creds["url"], Code: creds["code"], Token: creds["roomToken"], Name: args.Name})
	if err != nil {
		return nil, errors.Join(err, w.discharge(key))
	}
	w.collaboration = peer
	return func(context.Context) error {
		if err := peer.Close(); err != nil {
			return err
		}
		w.collaboration = nil
		return w.discharge(key)
	}, nil
}
