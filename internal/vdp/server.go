package vdp

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"voodoo/internal/graph"
)

// ServeDriver runs one standalone driver. SIGINT and SIGTERM use the same
// cancellation and receipt restoration path as a host disconnect.
func ServeDriver(parent context.Context, pipe string, h Hello, p graph.GraphProvider, caps []Capability) error {
	ctx, stop := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if pipe != "" {
		err = ServePipe(ctx, pipe, h, p, caps)
	} else {
		err = ServeStdio(ctx, h, p, caps)
	}
	// Suppress only a clean signal shutdown, never a joined restoration error.
	if err == context.Canceled && parent.Err() == nil {
		return nil
	}
	return err
}

func closeProvider(p graph.GraphProvider, err *error) {
	if closeErr := p.Close(); closeErr != nil {
		*err = errors.Join(*err, closeErr)
	}
}

func ServeStdio(ctx context.Context, h Hello, p graph.GraphProvider, caps []Capability) (err error) {
	if p == nil {
		return errors.New("vdp: missing provider")
	}
	defer closeProvider(p, &err)
	conn, err := stdioStream()
	if err != nil {
		return err
	}
	return serve(ctx, conn, h, p, caps)
}

func (w Welcome) valid() bool {
	if w.Version != Version || !graph.ValidProviderID(w.Driver) {
		return false
	}
	seen := make(map[string]bool, len(w.Capabilities))
	for _, c := range w.Capabilities {
		if c.Name == "" || len(c.Name) > 128 || strings.TrimSpace(c.Name) != c.Name || c.Version == 0 || seen[c.Name] {
			return false
		}
		seen[c.Name] = true
	}
	return true
}

type serverSub struct {
	stop context.CancelFunc
	done chan struct{}
}

type server struct {
	ctx  context.Context
	conn *stream
	p    graph.GraphProvider
	subs map[string]*serverSub
	undo []string
}

func serve(parent context.Context, conn *stream, h Hello, p graph.GraphProvider, caps []Capability) (err error) {
	defer conn.close()
	if err := h.validate(); err != nil {
		return err
	}
	if caps == nil {
		caps = []Capability{}
	}
	welcome := Welcome{Version: Version, Driver: p.ID(), Capabilities: caps}
	if !welcome.valid() {
		return errors.New("vdp: invalid provider ID or capabilities")
	}
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(ctx, conn.close)
	defer stop()
	timer := time.AfterFunc(timeout, conn.close)
	f, err := conn.read()
	if !timer.Stop() {
		return context.DeadlineExceeded
	}
	if err != nil {
		if parent.Err() != nil {
			return parent.Err()
		}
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
	if err := reply(ctx, conn, f.ID, welcome, nil); err != nil {
		return err
	}
	s := &server{ctx: ctx, conn: conn, p: p, subs: make(map[string]*serverSub)}
	defer func() {
		cancel()
		s.stopSubscriptions()
		if restoreErr := s.restore(); restoreErr != nil {
			err = errors.Join(err, restoreErr)
		}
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
			if decode(f.Params, &struct{}{}) != nil {
				if err := reply(ctx, conn, f.ID, nil, invalidParams()); err != nil {
					return err
				}
				continue
			}
			s.stopSubscriptions()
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

func invalidParams() *RPCError {
	return &RPCError{Code: -32602, Message: "invalid parameters"}
}

func (s *server) dispatch(f Frame) (any, error) {
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	defer cancel()
	switch f.Method {
	case MethodQuery:
		var q Query
		if decode(f.Params, &q) != nil {
			return nil, invalidParams()
		}
		nodes, err := s.p.Query(ctx, q)
		if nodes == nil && err == nil {
			nodes = []graph.Node{}
		}
		return nodes, err
	case MethodRead:
		var ref Read
		if decode(f.Params, &ref) != nil || ref.Node == "" || ref.Name == "" {
			return nil, invalidParams()
		}
		return s.p.Read(ctx, ref)
	case MethodWrite, MethodInvoke:
		if len(s.undo) >= 4096 {
			return nil, errors.New("vdp: rollback journal full")
		}
		var e Effect
		var err error
		if f.Method == MethodWrite {
			var w struct {
				Write
				Expected json.RawMessage `json:"expected"`
			}
			if decode(f.Params, &w) != nil || w.Cell.Node == "" || w.Cell.Name == "" || len(w.Value) == 0 {
				return nil, invalidParams()
			}
			// Explicit null must not silently turn a conditional write into
			// an unconditional one. Only omission skips the revision check.
			if w.Expected != nil && (decode(w.Expected, &w.Write.Expected) != nil || w.Write.Expected == nil) {
				return nil, invalidParams()
			}
			e, err = s.p.Write(ctx, w.Write)
		} else {
			var a Invoke
			if decode(f.Params, &a) != nil || a.Node == "" || a.Name == "" {
				return nil, invalidParams()
			}
			e, err = s.p.Invoke(ctx, a)
		}
		if e.UndoID != "" {
			s.undo = append(s.undo, e.UndoID)
		}
		return e, err
	case MethodSubscribe:
		// Only the dispatch loop owns the map. Reap streams that ended
		// on the provider side even if the host never unsubscribes.
		for id, active := range s.subs {
			select {
			case <-active.done:
				delete(s.subs, id)
			default:
			}
		}
		var sub Subscribe
		if decode(f.Params, &sub) != nil || sub.ID == "" || len(sub.ID) > 128 || s.subs[sub.ID] != nil || len(s.subs) >= maxSubscriptions {
			return nil, invalidParams()
		}
		return struct{}{}, s.subscribe(sub)
	case MethodUnsubscribe:
		var sub Unsubscribe
		if decode(f.Params, &sub) != nil || s.subs[sub.ID] == nil {
			return nil, invalidParams()
		}
		active := s.subs[sub.ID]
		active.stop()
		<-active.done // Nothing from this subscription may follow the acknowledgement.
		delete(s.subs, sub.ID)
		return struct{}{}, nil
	case MethodRollback:
		var rb Rollback
		if decode(f.Params, &rb) != nil || rb.UndoID == "" {
			return nil, invalidParams()
		}
		i := slices.Index(s.undo, rb.UndoID)
		if i < 0 {
			return nil, invalidParams()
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
	var failures []error
	for _, id := range slices.Backward(s.undo) {
		if err := s.p.Rollback(ctx, id); err != nil {
			failures = append(failures, err)
		}
	}
	s.undo = nil
	return errors.Join(failures...)
}

func (s *server) stopSubscriptions() {
	for _, sub := range s.subs {
		sub.stop()
	}
	for _, sub := range s.subs {
		<-sub.done
	}
	clear(s.subs)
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
	done := make(chan struct{})
	s.subs[req.ID] = &serverSub{stop: cancel, done: done}
	go func() {
		defer close(done)
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-ch:
				if ctx.Err() != nil {
					return
				}
				if !ok {
					ev = graph.Event{Topic: subscriptionClosed}
				}
				b, err := json.Marshal(Event{Subscription: req.ID, Event: ev})
				if err != nil || s.conn.send(s.ctx, Frame{JSONRPC: "2.0", Method: MethodEvent, Params: b}) != nil {
					s.conn.close()
					return
				}
				if !ok {
					return
				}
			}
		}
	}()
	return nil
}
