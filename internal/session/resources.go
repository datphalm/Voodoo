package session

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	goruntime "runtime"
	"strings"

	"voodoo/internal/expose"
	"voodoo/internal/ghost"
	"voodoo/internal/graft"
	"voodoo/internal/layer"
	"voodoo/internal/relay"
	"voodoo/internal/replay"
	"voodoo/internal/runtime"
)

func requireWindowsDesktop() error {
	if goruntime.GOOS != "windows" {
		return fmt.Errorf("native window mods, overlays and Window Portal require Windows with Desktop Window Manager (DWM): %w", errors.ErrUnsupported)
	}
	return nil
}

type ReplayConfig struct {
	Tape  replay.Tape   `json:"tape"`
	Rules []replay.Rule `json:"rules,omitempty"`
}

type RelayConfig struct {
	Addr, Token, CertFile, KeyFile, URL, Code, Room string
}

type bridge struct {
	client *relay.Client
	cancel context.CancelFunc
	done   chan struct{}
}

func (b *bridge) close() error { b.cancel(); err := b.client.Close(); <-b.done; return err }

func (w *workspace) resource(ctx context.Context, op string, r Request) (any, error) {
	if op == "layer.attach" || op == "graft.attach" {
		if err := requireWindowsDesktop(); err != nil {
			return nil, err
		}
	}
	kind, verb, _ := strings.Cut(op, ".")
	if owner := w.owners[kind]; owner != "" && (verb == "stop" || verb == "detach" || verb == "leave") {
		return nil, fmt.Errorf("%s belongs to mod %q, undo that mod first", kind, owner)
	}
	config := func(dst any) error {
		if len(r.Config) == 0 {
			return nil
		}
		d := json.NewDecoder(bytes.NewReader(r.Config))
		d.DisallowUnknownFields()
		return d.Decode(dst)
	}
	var err error
	switch op {
	case "expose.start":
		if w.gateway != nil {
			return nil, errors.New("expose already running")
		}
		var spec runtime.ExposeSpec
		if err := config(&spec); err != nil {
			return nil, err
		}
		if r.Port != 0 {
			if r.Port < 1 || r.Port > 65535 {
				return nil, errors.New("invalid port")
			}
			spec.Port = uint16(r.Port)
		}
		w.gateway, err = expose.Start(w.ctx, expose.Config{Graph: w.graph, Spec: spec, Publish: w.publish, Subscribe: w.events})
		if err != nil {
			return nil, err
		}
		return map[string]string{"url": w.gateway.URL(), "token": w.gateway.Token()}, nil
	case "expose.stop":
		if w.gateway != nil {
			err = w.gateway.Close()
			w.gateway = nil
		}
	case "expose.status":
		if w.gateway == nil {
			return map[string]bool{"running": false}, nil
		}
		out := map[string]any{"running": true, "url": w.gateway.URL(), "owner": w.owners["expose"]}
		if r.Action == "credentials" {
			out["token"] = w.gateway.Token()
		}
		return out, nil
	case "replay.start":
		if w.tape != nil {
			return nil, errors.New("replay already running")
		}
		var cfg ReplayConfig
		if err := config(&cfg); err != nil {
			return nil, err
		}
		w.tape, err = replay.Start(w.ctx, cfg.Tape, cfg.Rules, r.Port)
		if err != nil {
			return nil, err
		}
		return map[string]string{"url": w.tape.URL}, nil
	case "replay.stop":
		if w.tape != nil {
			err = w.tape.Close()
			w.tape = nil
		}
	case "layer.attach":
		if w.overlay != nil {
			select {
			case <-w.overlay.Done():
				w.overlay = nil
				w.mirror = nil
				if err := errors.Join(w.discharge("graft"), w.discharge("layer")); err != nil {
					return nil, err
				}
			default:
				return nil, errors.New("overlay already attached")
			}
		}
		opts := layer.Options{Opacity: 230}
		if err := config(&opts); err != nil {
			return nil, err
		}
		if opts.Frame == "portal" {
			opts.PaintFrame = portalPainter
		}
		if r.HWND == 0 {
			if r.PID == 0 {
				r.PID = uint32(w.session.PID)
			}
			if r.PID == 0 {
				return nil, errors.New("supply an HWND or PID")
			}
			r.HWND, err = layer.WindowForPID(int(r.PID))
			if err != nil {
				return nil, err
			}
		}
		if err := w.track(ctx, "layer"); err != nil {
			return nil, err
		}
		w.overlay, err = layer.Attach(w.ctx, r.HWND, opts)
		if err != nil {
			return nil, errors.Join(err, w.discharge("layer"))
		}
		return map[string]any{"hwnd": w.overlay.HWND(), "target": r.HWND}, nil
	case "layer.detach":
		if w.overlay != nil {
			err = w.overlay.Close()
			w.overlay = nil
			w.mirror = nil
			err = errors.Join(err, w.discharge("graft"), w.discharge("layer"))
		}
	case "layer.list", "graft.list":
		var hwnd uintptr
		if w.overlay != nil {
			select {
			case <-w.overlay.Done():
			default:
				hwnd = w.overlay.HWND()
			}
		}
		return map[string]any{"hwnd": hwnd, "registrations": graft.Active(), "mirror": w.mirror != nil && !w.mirror.Closed(), "owner": w.owners[kind]}, nil
	case "graft.attach":
		if w.overlay == nil {
			return nil, errors.New("attach a layer first")
		}
		opts := graft.Options{Opacity: 255}
		if err := config(&opts); err != nil {
			return nil, err
		}
		if r.Source == 0 {
			if r.PID == 0 {
				return nil, errors.New("supply --source or --pid")
			}
			r.Source, err = layer.WindowForPID(int(r.PID))
			if err != nil {
				return nil, err
			}
		}
		if w.mirror != nil && !w.mirror.Closed() {
			return nil, errors.New("graft already attached")
		}
		if w.mirror != nil {
			if err := w.discharge("graft"); err != nil {
				return nil, err
			}
		}
		if err := w.track(ctx, "graft"); err != nil {
			return nil, err
		}
		w.mirror, err = w.overlay.Graft(r.Source, opts)
		if err != nil {
			return nil, errors.Join(err, w.discharge("graft"))
		}
		return map[string]any{"source": r.Source, "destination": w.overlay.HWND()}, nil
	case "graft.detach":
		if w.mirror != nil {
			err = errors.Join(w.mirror.Close(), w.discharge("graft"))
			w.mirror = nil
		}
	case "ghost.cdp", "ghost.window":
		var d ghost.Dispatcher
		if op == "ghost.cdp" {
			if w.page == nil {
				return nil, errors.New("select a connected tab")
			}
			d = w.page.Input()
		} else {
			win, err := ghost.NewWindow(r.HWND)
			if err != nil {
				return nil, err
			}
			d = win
		}
		switch r.Action {
		case "key":
			err = d.Key(ctx, r.Name)
		case "text":
			err = d.Text(ctx, r.Name)
		case "click":
			var pos struct{ X, Y int }
			if err := config(&pos); err != nil {
				return nil, err
			}
			err = d.Click(ctx, pos.X, pos.Y)
		default:
			return nil, errors.New("unknown input action")
		}
	case "relay.status":
		if w.room == nil {
			return map[string]bool{"running": false}, nil
		}
		if r.Action == "credentials" {
			return w.credentials, nil
		}
		out := map[string]any{"running": true, "url": w.room.URL(), "owner": w.owners["relay"]}
		if w.collaboration != nil {
			out["sync"] = w.collaboration.Status()
		}
		return out, nil
	case "relay.serve", "relay.join":
		var cfg RelayConfig
		if err := config(&cfg); err != nil {
			return nil, err
		}
		if op == "relay.serve" {
			if w.room != nil {
				return nil, errors.New("relay already running")
			}
			if cfg.Token == "" {
				cfg.Token = rand.Text() + rand.Text()
			}
			room, err := relay.Listen(relay.Config{Addr: cfg.Addr, Token: cfg.Token, CertFile: cfg.CertFile, KeyFile: cfg.KeyFile})
			if err != nil {
				return nil, err
			}
			w.room = room
			code := relay.NewCode()
			w.credentials = map[string]string{"url": room.URL(), "code": code, "roomToken": relay.RoomToken(cfg.Token, code)}
			return w.credentials, nil
		}
		if w.bridge != nil {
			return nil, errors.New("leave the existing relay first")
		}
		c, err := relay.Join(ctx, cfg.URL, cfg.Code, cfg.Token)
		if err != nil {
			return nil, err
		}
		if cfg.Room == "" {
			cfg.Room = cfg.Code
		}
		life, cancel := context.WithCancel(w.ctx)
		b := &bridge{client: c, cancel: cancel, done: make(chan struct{})}
		info := w.host.sc.Info()
		w.bridge = b
		go func() {
			defer close(b.done)
			defer c.Close()
			if err := relay.Bridge(life, c, info.WSURL, info.Token, cfg.Room); err != nil && life.Err() == nil {
				w.report(err)
			}
		}()
		return map[string]string{"id": c.ID(), "room": cfg.Room}, nil
	case "relay.leave":
		if w.bridge != nil {
			err = w.bridge.close()
			w.bridge = nil
		}
		if w.room != nil {
			err = errors.Join(err, w.room.Close())
			w.room = nil
			w.credentials = nil
		}
	default:
		return nil, fmt.Errorf("unknown operation %q", op)
	}
	return map[string]bool{"ok": err == nil}, err
}
