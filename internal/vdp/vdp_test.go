package vdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

func TestExternalDriver(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "driver.exe")
	if b, err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "./testdata/driver").CombinedOutput(); err != nil {
		t.Fatalf("build driver: %v: %s", err, b)
	}
	t.Run("child-authority", func(t *testing.T) {
		for _, key := range []string{"VOODOO_SIDECAR_TOKEN", "VOODOO_RELAY_TOKEN", "VOODOO_DRIVER_DIR"} {
			t.Setenv(key, "parent-only")
		}
		t.Setenv(envSession, "parent")
		t.Setenv(envToken, "parent-secret-credential")
		t.Setenv("VOODOO_VDP_OWNED", "1")
		c, err := Start(t.Context(), exe, "--check-env=unowned")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
		t.Setenv("VOODOO_VDP_OWNED", "0")
		wal := journal.WALStore{Dir: t.TempDir()}
		c, err = StartOwned(t.Context(), wal, exe, "--check-env=owned")
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
		if claims, err := wal.Pending(t.Context()); err != nil || len(claims) != 0 {
			t.Fatal("orphaned driver", err)
		}
	})
	t.Run("disconnect-grace", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
		defer cancel()
		c, err := Start(ctx, exe, "--rollback-delay", "2200ms")
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		if _, err := c.Invoke(ctx, Invoke{Node: "workspace/counter", Name: "increment"}); err != nil {
			t.Fatal(err)
		}
		c.conn.close()
		select {
		case <-c.Done():
			// The test driver exits with an error unless the outstanding
			// receipt has actually been restored before provider.Close.
			if err := c.Close(); err != nil {
				t.Fatal("child did not finish rollback", err)
			}
		case <-ctx.Done():
			t.Fatal("child was not reaped")
		}
	})
	t.Run("owned", func(t *testing.T) {
		wal := journal.WALStore{Dir: t.TempDir()}
		ctx := t.Context()
		c, err := StartOwned(ctx, wal, exe)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		pending, err := wal.Pending(ctx)
		if err != nil || len(pending) != 1 || pending[0].Kind != "driver" || pending[0].PID <= 1 || pending[0].Identity == "" {
			t.Fatal(pending, err)
		}
		testDriverBridge(t, c)
		if _, err = c.Invoke(ctx, Invoke{Node: "workspace/counter", Name: "increment"}); err != nil {
			t.Fatal(err)
		}
		if err = c.Close(); err != nil {
			t.Fatal(err)
		}
		if pending, err = wal.Pending(ctx); err != nil || len(pending) != 0 {
			t.Fatal(pending, err)
		}
		if _, err = c.Query(ctx, Query{}); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
		if _, err = c.Subscribe(ctx, graph.Subscription{}); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
		if c, err := StartOwned(ctx, journal.WALStore{Dir: exe}, exe); err == nil {
			c.Close()
			t.Fatal("proceeded without journal")
		}
		if c, err := Start(ctx, exe+".missing"); err == nil {
			c.Close()
			t.Fatal("started missing driver")
		}
	})
	for _, name := range []string{"pipe", "stdio", "bad-auth", "abrupt-disconnect"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var c *Client
			var err error
			if name == "stdio" {
				c, err = Start(ctx, exe)
			} else {
				h, err := NewSession()
				if err != nil {
					t.Fatal(err)
				}
				pipe := PipePrefix + h.Session
				child := exec.CommandContext(ctx, exe, "--pipe", pipe)
				child.Env = append(child.Environ(), envSession+"="+h.Session, envToken+"="+h.Token)
				var stderr bytes.Buffer
				child.Stderr = &stderr
				if err = child.Start(); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- child.Wait() }()
				defer func() {
					select {
					case err := <-done:
						if name == "bad-auth" {
							if err == nil || !strings.Contains(stderr.String(), "unauthorized") || strings.Contains(stderr.String(), h.Token) {
								t.Errorf("unclean auth failure: %v %q", err, stderr.String())
							}
						} else if err != nil {
							t.Errorf("driver exit: %v %s", err, stderr.String())
						}
					case <-time.After(3 * time.Second):
						cancel()
						<-done
						t.Error("driver failed to exit")
					}
					assertPipeGone(t, pipe)
				}()
				if name == "bad-auth" {
					h.Token = strings.Repeat("x", 64)
				}
				c, err = DialPipe(ctx, pipe, h)
				if name == "bad-auth" {
					var rpc *RPCError
					if c != nil || !errors.As(err, &rpc) || rpc.Code != -32001 {
						t.Fatalf("unexpected auth result: %v %v", c, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			w := c.Welcome()
			if w.Version != 1 || len(w.Capabilities) != 6 || w.Driver != "test-driver" {
				t.Fatal(w)
			}
			const node = "workspace/counter"
			if name == "abrupt-disconnect" {
				if _, err := c.Invoke(ctx, Invoke{Node: node, Name: "increment"}); err != nil {
					t.Fatal(err)
				}
				c.conn.close()
				<-c.Done()
				return
			}
			bus := make(chan graph.Event, 16)
			r := graph.NewRegistry(func(e graph.Event) { bus <- e })
			defer r.Close()
			if err := r.Register(c); err != nil {
				t.Fatal(err)
			}
			ns, err := r.Query(ctx, graph.Selector{CSS: "counter[unit=items][provider=test-driver]", Kind: graph.VDP})
			if err != nil || len(ns) != 1 || ns[0].ID != "test-driver/"+node {
				t.Fatalf("query: %+v %v", ns, err)
			}
			ref := graph.CellRef{Node: ns[0].ID, Name: "count"}
			subCtx, stop := context.WithCancel(ctx)
			stream, err := r.Subscribe(subCtx, graph.Subscription{Cells: []graph.CellRef{ref}})
			if err != nil {
				stop()
				t.Fatal(err)
			}
			defer stop()
			// Force an overlapped write larger than both 64 KiB pipe buffers.
			args, _ := json.Marshal(strings.Repeat("x", 192<<10))
			effect, err := r.Invoke(ctx, graph.Action{Node: ref.Node, Name: "increment", Args: args})
			if err != nil || string(effect.Value) != "1" || effect.UndoID != "test-driver/receipt/1" {
				t.Fatalf("invoke: %+v %v", effect, err)
			}
			for _, ch := range []<-chan graph.Event{stream, bus} {
				select {
				case event := <-ch:
					if event.Cell != "count" || event.Node != ref.Node || event.Topic != "state.changed" || string(event.Data) != "1" {
						t.Fatal(event)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			stop()
			select {
			case _, ok := <-stream:
				if ok {
					t.Fatal("subscription still open")
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			cell, err := r.Read(ctx, ref)
			if err != nil || string(cell.Value) != "1" {
				t.Fatal(cell, err)
			}
			expected := uint64(0)
			if _, err := r.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage("4"), Expected: &expected}); err == nil {
				t.Fatal("accepted stale write")
			}
			if err := r.Rollback(ctx, effect.UndoID); err != nil {
				t.Fatal(err)
			}
			if err := r.Rollback(ctx, effect.UndoID); err == nil {
				t.Fatal("double rollback")
			}
			cell, err = r.Read(ctx, ref)
			if err != nil || string(cell.Value) != "0" {
				t.Fatal(cell, err)
			}
			var wg sync.WaitGroup
			for range 16 {
				wg.Go(func() {
					if got, err := r.Read(ctx, ref); err != nil || string(got.Value) != "0" {
						t.Errorf("concurrent read: %+v %v", got, err)
					}
				})
			}
			wg.Wait()
			for _, v := range []string{"40", "42"} {
				if _, err := r.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage(v)}); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-c.Done():
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestPipeCancellation(t *testing.T) {
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DialPipe(t.Context(), PipePrefix+"unsafe/remote", h); err == nil {
		t.Fatal("accepted a path")
	}
	if _, err := DialPipe(t.Context(), "\\\\remote\\pipe\\voodoo-vdp-abc", h); err == nil {
		t.Fatal("accepted remote pipe")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	r := graph.NewRegistry(nil)
	if err := ServePipe(ctx, PipePrefix+h.Session, h, r, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := r.Query(t.Context(), graph.Selector{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal("registry not closed", err)
	}
}
func TestPipeReopenAndConcurrentClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	name := PipePrefix + h.Session
	for i := range 12 {
		result := make(chan error, 1)
		go func() { result <- ServePipe(ctx, name, h, graph.NewRegistry(nil), nil) }()
		c, err := DialPipe(ctx, name, h)
		if err != nil {
			t.Fatalf("cycle %d: %v", i, err)
		}
		subCtx, stop := context.WithCancel(ctx)
		ch, err := c.Subscribe(subCtx, graph.Subscription{})
		if err != nil {
			stop()
			c.Close()
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(stop)
		for range 3 {
			wg.Go(func() {
				if err := c.Close(); err != nil {
					t.Errorf("close %d: %v", i, err)
				}
			})
		}
		wg.Wait()
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("server %d: %v", i, err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("unexpected event")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}

func TestDispatchRejectsInvalidRequestsBeforeMutation(t *testing.T) {
	r := graph.NewRegistry(nil)
	defer r.Close()
	s := server{ctx: t.Context(), p: r, undo: []string{"kept"}}
	for _, method := range []string{MethodQuery, MethodRead, MethodWrite, MethodInvoke, MethodRollback, MethodSubscribe, MethodUnsubscribe} {
		var rpc *RPCError
		if _, err := s.dispatch(Frame{Method: method, Params: json.RawMessage(`{"unknown":true}`)}); !errors.As(err, &rpc) || rpc.Code != -32602 || !strings.Contains(rpc.Error(), "invalid parameters") {
			t.Errorf("%s: %v", method, err)
		}
	}
	if _, err := s.dispatch(Frame{Method: "unsupported"}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := s.dispatch(Frame{Method: MethodRollback, Params: json.RawMessage(`{"undoId":"kept"}`)}); err == nil || len(s.undo) != 1 || s.undo[0] != "kept" {
		t.Fatal("dropped failed receipt", err)
	}
	s.undo = make([]string, 4096)
	if _, err := s.dispatch(Frame{Method: MethodInvoke, Params: json.RawMessage(`{"node":"x","name":"run"}`)}); err == nil || !strings.Contains(err.Error(), "journal full") {
		t.Fatal(err)
	}
}

func TestHelloBindsVersionSessionAndToken(t *testing.T) {
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	for name, invalid := range map[string]Hello{
		"session": {Version, other.Session, h.Token},
		"version": {Version + 1, h.Session, h.Token},
		"token":   {Version, h.Session, other.Token},
	} {
		t.Run(name, func(t *testing.T) {
			a, b := net.Pipe()
			defer b.Close()
			if err := b.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				t.Fatal(err)
			}
			p := graph.NewRegistry(nil)
			defer p.Close()
			done := make(chan error, 1)
			go func() { done <- serve(t.Context(), newStream(a, a), h, p, nil) }()
			params, _ := json.Marshal(invalid)
			if err := WriteFrame(b, Frame{JSONRPC: "2.0", ID: json.RawMessage("7"), Method: MethodHello, Params: params}); err != nil {
				t.Fatal(err)
			}
			reply, err := ReadFrame(b)
			b.Close()
			if serveErr := <-done; serveErr == nil || err != nil || reply.Error == nil || reply.Error.Code != -32001 || string(reply.ID) != "7" {
				t.Fatalf("expected unauthorized reply, got %v (read %v, serve %v)", reply.Error, err, serveErr)
			}
		})
	}
}

func TestTransportPreflightAndBounds(t *testing.T) {
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	pipe := PipePrefix + h.Session
	if _, err := Start(ctx, "missing"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := DialPipe(ctx, pipe, h); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := DialPipe(t.Context(), pipe, Hello{}); err == nil {
		t.Fatal("accepted invalid session")
	}
	if ServePipe(ctx, pipe, h, nil, nil) == nil || ServeStdio(ctx, h, nil, nil) == nil || ServePipe(t.Context(), pipe, Hello{}, graph.NewRegistry(nil), nil) == nil || ServePipe(t.Context(), "invalid/pipe", h, graph.NewRegistry(nil), nil) == nil {
		t.Fatal("invalid server")
	}
	c := Client{calls: make(map[uint64]chan response), subs: make(map[string]*clientSub)}
	for i := range 128 {
		c.calls[uint64(i)] = nil
	}
	for i := range maxSubscriptions {
		c.subs[strconv.Itoa(i)] = nil
	}
	if _, err := c.Subscribe(t.Context(), graph.Subscription{}); err == nil {
		t.Fatal("unbounded subscriptions")
	}
	if _, err := c.Query(t.Context(), Query{}); err == nil {
		t.Fatal("unbounded calls")
	}
	if _, err := c.Query(ctx, Query{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := c.Invoke(t.Context(), Invoke{Args: json.RawMessage("{")}); err == nil {
		t.Fatal("sent invalid arguments")
	}
}

func TestInterruptedSession(t *testing.T) {
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []string{"version", "invalid-event", "invalid-id", "partial", "cancel-write", "invalid-write", "rollback-declined"} {
		t.Run(tc, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			a, b := net.Pipe()
			defer a.Close()
			defer b.Close()
			deadline, _ := ctx.Deadline()
			if err := b.SetDeadline(deadline); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			call, stop := context.WithCancel(ctx)
			defer stop()
			go func() {
				c, err := connect(ctx, newStream(a, a), h, nil)
				if err == nil {
					switch tc {
					case "cancel-write", "invalid-write":
						_, err = c.Write(call, Write{Value: json.RawMessage("1")})
					case "rollback-declined":
						err = c.Rollback(ctx, "receipt")
					default:
						_, err = c.Query(ctx, Query{})
					}
					if tc == "rollback-declined" {
						c.conn.close()
					}
					<-c.Done()
				}
				result <- err
			}()
			hello, err := ReadFrame(b)
			if err != nil || hello.Method != MethodHello {
				t.Fatal(err)
			}
			version := Version
			if tc == "version" {
				version++
			}
			welcome, _ := json.Marshal(Welcome{Version: version, Driver: "test"})
			if err := WriteFrame(b, Frame{JSONRPC: "2.0", ID: hello.ID, Result: welcome}); err != nil {
				t.Fatal(err)
			}
			if tc != "version" {
				req, err := ReadFrame(b)
				if err != nil {
					t.Fatal(err)
				}
				switch tc {
				case "invalid-event":
					err = WriteFrame(b, Frame{JSONRPC: "2.0", Method: MethodEvent, Params: json.RawMessage("{}")})
				case "invalid-id":
					err = WriteFrame(b, Frame{JSONRPC: "2.0", ID: json.RawMessage(`"wrong"`), Result: json.RawMessage("1")})
				case "partial":
					_, err = b.Write([]byte{4, 0})
					b.Close()
				case "cancel-write":
					stop()
				case "invalid-write":
					err = WriteFrame(b, Frame{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage("null")})
				case "rollback-declined":
					err = WriteFrame(b, Frame{JSONRPC: "2.0", ID: req.ID, Result: json.RawMessage(`{"restored":false}`)})
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			select {
			case err := <-result:
				if err == nil || errors.Is(err, context.DeadlineExceeded) {
					t.Fatal(err)
				}
				if tc == "cancel-write" && !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
				if strings.HasPrefix(tc, "invalid-") && !errors.Is(err, errFrame) {
					t.Fatal(err)
				}
			case <-ctx.Done():
				t.Fatal("connection failed to shut down")
			}
		})
	}
}

func testDriverBridge(t *testing.T, driver *Client) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(envSession, h.Session)
	t.Setenv(envToken, "")
	if _, err := SessionFromEnv(); err == nil {
		t.Fatal("empty token")
	}
	t.Setenv(envToken, h.Token)
	if got, err := SessionFromEnv(); err != nil || got != h {
		t.Fatal(got.Session, err)
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, newStream(b, b), h, driver, nil) }()
	c, err := connect(ctx, newStream(a, a), h, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ns, err := c.Query(ctx, Query{})
	if err != nil || len(ns) != 1 {
		t.Fatal(ns, err)
	}
	ref := graph.CellRef{Node: ns[0].ID, Name: "count"}
	events, err := c.Subscribe(ctx, graph.Subscription{Cells: []graph.CellRef{ref}})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.call(ctx, "unsupported", struct{}{}, nil); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := c.Rollback(ctx, "unknown"); err == nil {
		t.Fatal("unknown receipt")
	}
	if _, err := c.Read(ctx, Read{Node: ref.Node, Name: "missing"}); err == nil {
		t.Fatal("unknown cell")
	}
	effect, err := c.Write(ctx, Write{Cell: ref, Value: json.RawMessage("7")})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case ev := <-events:
		if string(ev.Data) != "7" {
			t.Fatal(ev)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := c.Rollback(ctx, effect.UndoID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := c.Invoke(ctx, Invoke{Node: ref.Node, Name: "increment"}); err != nil {
			t.Fatal(err)
		}
	}
	a.Close()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	<-c.Done()
	for range events {
	}
	cell, err := driver.Read(ctx, ref)
	if err != nil || string(cell.Value) != "0" {
		t.Fatalf("lost rollback on abrupt bridge disconnect: %+v %v", cell, err)
	}
}

func TestHandshakeCapabilities(t *testing.T) {
	q := Capability{Name: MethodQuery, Version: 1}
	for _, caps := range [][]Capability{{q, q}, {{Name: MethodRead}}, {{Version: 1}}, {{Name: " graph.query", Version: 1}}} {
		if (Welcome{Version: Version, Driver: "demo", Capabilities: caps}).valid() {
			t.Errorf("accepted inconsistent capability list: %+v", caps)
		}
	}
}

type endingProvider struct{ graph.GraphProvider }

func (endingProvider) Subscribe(ctx context.Context, sub graph.Subscription) (<-chan graph.Event, error) {
	ch := make(chan graph.Event)
	close(ch)
	return ch, nil
}

func TestProviderEndsReleaseSubscriptions(t *testing.T) {
	serverEnd, hostEnd := net.Pipe()
	defer serverEnd.Close()
	defer hostEnd.Close()
	if err := hostEnd.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatal(err)
	}
	s := server{ctx: t.Context(), conn: newStream(serverEnd, serverEnd), p: endingProvider{}, subs: make(map[string]*serverSub)}
	defer s.stopSubscriptions()
	f := Frame{Method: MethodSubscribe, Params: json.RawMessage(`{"id":"s","filter":{"selector":{}}}`)}
	for i := range maxSubscriptions + 1 {
		if _, err := s.dispatch(f); err != nil {
			t.Fatalf("reuse %d: %v", i, err)
		}
		ev, err := ReadFrame(hostEnd)
		if err != nil || ev.Method != MethodEvent || !bytes.Contains(ev.Params, []byte(subscriptionClosed)) {
			t.Fatal(ev, err)
		}
		<-s.subs["s"].done
	}
}

func TestInvalidArgumentsDoNotCloseOrMutate(t *testing.T) {
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	p := graph.NewRegistry(nil)
	defer p.Close()
	a, b := net.Pipe()
	defer b.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- serve(ctx, newStream(a, a), h, p, nil) }()
	c, err := connect(ctx, newStream(b, b), h, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, tc := range []struct{ method, args string }{
		{MethodClose, `{"unexpected":true}`},
		{MethodRead, `{"Node":"test","name":"value"}`},
		{MethodWrite, `{"cell":{"node":"test","name":"value"},"value":42,"expected":null}`},
		{MethodWrite, `{"cell":{"node":"test","name":"value"},"value":42,"expected":-1}`},
		{MethodWrite, `{"cell":{"node":"test","name":"value"},"value":42,"expected":18446744073709551616}`},
		{MethodRollback, `{"undoId":"stale"}`},
	} {
		var rpc *RPCError
		if err := c.call(ctx, tc.method, json.RawMessage(tc.args), nil); !errors.As(err, &rpc) || rpc.Code != -32602 {
			t.Fatalf("%s: %v", tc.args, err)
		}
	}
	if nodes, err := c.Query(ctx, Query{}); err != nil || nodes == nil || len(nodes) != 0 {
		t.Fatal(nodes, err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestSessionDeadlines(t *testing.T) {
	for _, mode := range []string{"hello", "blocked-reply", "partial", "idle"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := Hello{Version: Version, Session: "demo", Token: "0123456789abcdef"}
				p := graph.NewRegistry(nil)
				defer p.Close()
				a, b := net.Pipe()
				defer b.Close()
				done := make(chan error, 1)
				start := time.Now()
				go func() { done <- serve(t.Context(), newStream(a, a), h, p, nil) }()
				if mode != "hello" {
					params, _ := json.Marshal(h)
					if err := WriteFrame(b, Frame{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: MethodHello, Params: params}); err != nil {
						t.Fatal(err)
					}
					if mode != "blocked-reply" {
						if f, err := ReadFrame(b); err != nil || f.Error != nil {
							t.Fatal(f.Error, err)
						}
					}
				}
				switch mode {
				case "partial":
					if _, err := b.Write([]byte{3}); err != nil {
						t.Fatal(err)
					}
				case "idle":
					time.Sleep(2 * timeout)
					if err := WriteFrame(b, Frame{JSONRPC: "2.0", ID: json.RawMessage("2"), Method: MethodClose}); err != nil {
						t.Fatal(err)
					}
					if f, err := ReadFrame(b); err != nil || f.Error != nil {
						t.Fatal(f.Error, err)
					}
					if err := <-done; err != nil {
						t.Fatal(err)
					}
					return
				}
				if err := <-done; err == nil || time.Since(start) != timeout {
					t.Fatalf("expected timeout after %s, got %v after %s", timeout, err, time.Since(start))
				}
			})
		})
	}
}
