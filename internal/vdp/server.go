package vdp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"os"
	"slices"
	"sync"
	"time"

	"voodoo/internal/graph"
)

func ServeStdio(ctx context.Context, h Hello, p graph.GraphProvider, caps []Capability) error {
	if p == nil {
		return errors.New("vdp: missing provider")
	}
	err := serve(ctx, newStream(os.Stdin, os.Stdout), h, p, caps)
	return errors.Join(err, p.Close())
}

type server struct {
	ctx  context.Context
	conn *stream
	p    graph.GraphProvider
	subs map[string]context.CancelFunc
	wg   sync.WaitGroup
	undo []string
}

func serve(parent context.Context, conn *stream, h Hello, p graph.GraphProvider, caps []Capability) (err error) {
	defer conn.close()
	if err := h.validate(); err != nil {
		return err
	}
	if !graph.ValidProviderID(p.ID()) {
		return errors.New("vdp: invalid provider ID")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, conn.close)
	defer stop()
	timer := time.AfterFunc(timeout, conn.close)
	f, err := conn.read()
	timer.Stop()
	if err != nil {
		return err
	}
	var got Hello
	if f.Method != MethodHello || len(f.ID) == 0 || decode(f.Params, &got) != nil || got.Version != Version ||
		got.Session != h.Session || subtle.ConstantTimeCompare([]byte(got.Token), []byte(h.Token)) != 1 {
		if len(f.ID) != 0 {
			_ = reply(ctx, conn, f.ID, nil, &RPCError{Code: -32001, Message: "unauthorized session"})
		}
		return errors.New("vdp: unauthorized session")
	}
	if err := reply(ctx, conn, f.ID, Welcome{Version: Version, Driver: p.ID(), Capabilities: caps}, nil); err != nil {
		return err
	}
	s := &server{ctx: ctx, conn: conn, p: p, subs: make(map[string]context.CancelFunc)}
	defer func() {
		cancel()
		s.wg.Wait()
		err = errors.Join(err, s.restore())
	}()
	for {
		f, err := conn.read()
		if err != nil {
			if parent.Err() != nil {
				return parent.Err()
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if len(f.ID) == 0 || f.Method == "" {
			return errFrame
		}
		if f.Method == MethodClose {
			for _, stop := range s.subs {
				stop()
			}
			s.wg.Wait()
			err := s.restore()
			return errors.Join(err, reply(ctx, conn, f.ID, struct{}{}, err))
		}
		result, err := s.dispatch(f)
		if err := reply(ctx, conn, f.ID, result, err); err != nil {
			return err
		}
	}
}

func reply(ctx context.Context, c *stream, id json.RawMessage, result any, err error) error {
	f := Frame{JSONRPC: "2.0", ID: id}
	if err != nil {
		switch {
		case errors.As(err, &f.Error):
		case errors.Is(err, graph.ErrUnsupported):
			f.Error = &RPCError{Code: -32601, Message: "unsupported method"}
		default:
			f.Error = &RPCError{Code: -32000, Message: err.Error()}
		}
	} else {
		f.Result, err = json.Marshal(result)
		if err != nil {
			return err
		}
	}
	return c.send(ctx, f)
}

func (s *server) dispatch(f Frame) (any, error) {
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	invalid := &RPCError{Code: -32602, Message: "invalid parameters"}
	switch f.Method {
	case MethodQuery:
		var q Query
		if decode(f.Params, &q) != nil {
			return nil, invalid
		}
		return s.p.Query(ctx, q)
	case MethodRead:
		var ref Read
		if decode(f.Params, &ref) != nil || ref.Node == "" || ref.Name == "" {
			return nil, invalid
		}
		return s.p.Read(ctx, ref)
	case MethodWrite, MethodInvoke:
		if len(s.undo) >= 4096 {
			return nil, errors.New("vdp: rollback journal full")
		}
		var e Effect
		var err error
		if f.Method == MethodWrite {
			var w Write
			if decode(f.Params, &w) != nil || w.Cell.Node == "" || w.Cell.Name == "" || len(w.Value) == 0 {
				return nil, invalid
			}
			e, err = s.p.Write(ctx, w)
		} else {
			var a Invoke
			if decode(f.Params, &a) != nil || a.Node == "" || a.Name == "" {
				return nil, invalid
			}
			e, err = s.p.Invoke(ctx, a)
		}
		if e.UndoID != "" {
			s.undo = append(s.undo, e.UndoID)
		}
		return e, err
	case MethodSubscribe:
		var sub Subscribe
		if decode(f.Params, &sub) != nil || sub.ID == "" || len(sub.ID) > 128 || s.subs[sub.ID] != nil || len(s.subs) >= maxSubscriptions {
			return nil, invalid
		}
		return struct{}{}, s.subscribe(sub)
	case MethodUnsubscribe:
		var sub Unsubscribe
		if decode(f.Params, &sub) != nil || s.subs[sub.ID] == nil {
			return nil, invalid
		}
		s.subs[sub.ID]()
		delete(s.subs, sub.ID)
		return struct{}{}, nil
	case MethodRollback:
		var rb Rollback
		if decode(f.Params, &rb) != nil || rb.UndoID == "" {
			return nil, invalid
		}
		i := slices.Index(s.undo, rb.UndoID)
		if i < 0 {
			return nil, invalid
		}
		if err := s.p.Rollback(ctx, rb.UndoID); err != nil {
			return nil, err
		}
		s.undo = slices.Delete(s.undo, i, i+1)
		return RollbackResult{Restored: true}, nil
	}
	return nil, graph.ErrUnsupported
}

func (s *server) restore() error {
	if len(s.undo) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var err error
	for _, id := range slices.Backward(s.undo) {
		err = errors.Join(err, s.p.Rollback(ctx, id))
	}
	s.undo = nil
	return err
}

func (s *server) subscribe(req Subscribe) error {
	ctx, cancel := context.WithCancel(s.ctx)
	timer := time.AfterFunc(timeout, cancel)
	ch, err := s.p.Subscribe(ctx, req.Filter)
	if !timer.Stop() {
		return context.DeadlineExceeded
	}
	if err != nil || ch == nil {
		cancel()
		if err == nil {
			err = graph.ErrUnsupported
		}
		return err
	}
	s.subs[req.ID] = cancel
	s.wg.Go(func() {
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if !ok {
					if ctx.Err() == nil {
						b, _ := json.Marshal(Event{Subscription: req.ID, Event: graph.Event{Topic: subscriptionClosed}})
						_ = s.conn.send(s.ctx, Frame{JSONRPC: "2.0", Method: MethodEvent, Params: b})
					}
					return
				}
				b, err := json.Marshal(Event{Subscription: req.ID, Event: ev})
				if err != nil || s.conn.send(s.ctx, Frame{JSONRPC: "2.0", Method: MethodEvent, Params: b}) != nil {
					s.conn.close()
					return
				}
			}
		}
	})
	return nil
}
