package vdp

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

// VDP uses the existing event notification for a provider-initiated end
// of stream. Other subscriptions on the same connection remain active.
const subscriptionClosed = "vdp.subscription.closed"

type response struct {
	frame Frame
	err   error
}

type clientSub struct {
	events chan graph.Event
	stop   func() bool
}

type Client struct {
	conn     *stream
	welcome  Welcome
	next     atomic.Uint64
	mu       sync.Mutex
	calls    map[uint64]chan response
	subs     map[string]*clientSub
	mutated  bool
	done     chan struct{}
	waitErr  error
	once     sync.Once
	closeErr error
}

var _ graph.GraphProvider = (*Client)(nil)

func (c *Client) ID() string               { return c.welcome.Driver }
func (c *Client) Kind() graph.ProviderKind { return graph.VDP }
func (c *Client) Done() <-chan struct{}    { return c.done }

func (c *Client) Welcome() Welcome {
	w := c.welcome
	w.Capabilities = slices.Clone(w.Capabilities)
	for i := range w.Capabilities {
		w.Capabilities[i].Schema = bytes.Clone(w.Capabilities[i].Schema)
	}
	return w
}

// Start owns the driver until Close. ctx bounds startup and negotiation.
func Start(ctx context.Context, command string, args ...string) (*Client, error) {
	return start(ctx, nil, command, args...)
}

func StartOwned(ctx context.Context, wal journal.WALStore, command string, args ...string) (*Client, error) {
	return start(ctx, &wal, command, args...)
}

type child struct {
	*exec.Cmd
	wal   *journal.WALStore
	claim string
}

func start(ctx context.Context, wal *journal.WALStore, command string, args ...string) (*Client, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	hello, err := NewSession()
	if err != nil {
		return nil, err
	}
	cmd := exec.Command(command, args...)
	// The parent might itself be a VDP child. Never let its authority,
	// local registry configuration or relay credentials cross this boundary.
	cmd.Env = slices.DeleteFunc(cmd.Environ(), func(kv string) bool {
		key, _, _ := strings.Cut(kv, "=")
		key = strings.ToUpper(key)
		return strings.HasPrefix(key, "VOODOO_VDP_") || strings.HasPrefix(key, "VOODOO_SIDECAR_") ||
			key == "VOODOO_RELAY_TOKEN" || key == "VOODOO_DRIVER_DIR"
	})
	cmd.Env = append(cmd.Env, envSession+"="+hello.Session, envToken+"="+hello.Token)
	if wal != nil {
		cmd.Env = append(cmd.Env, "VOODOO_VDP_OWNED=1")
	}
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	owner := &child{Cmd: cmd, wal: wal}
	if wal != nil {
		owner.claim, err = wal.TrackProcess(ctx, "driver", cmd.Process)
		if err != nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			return nil, err
		}
	}
	return connect(ctx, newStream(out, in), hello, owner)
}

func connect(ctx context.Context, s *stream, h Hello, cmd *child) (*Client, error) {
	c := &Client{conn: s, done: make(chan struct{}), calls: make(map[uint64]chan response), subs: make(map[string]*clientSub)}
	go c.listen(cmd)
	err := c.call(ctx, MethodHello, h, &c.welcome)
	if err == nil && !c.welcome.valid() {
		err = errors.New("vdp: incompatible handshake")
	}
	if err != nil {
		c.conn.close()
		<-c.done
		return nil, err
	}
	return c, nil
}

func (c *Client) listen(cmd *child) {
	var err error
	for {
		var f Frame
		f, err = c.conn.read()
		if err != nil {
			break
		}
		if f.Method != "" {
			var e Event
			if f.Method != MethodEvent || len(f.ID) != 0 || decode(f.Params, &e) != nil || e.Subscription == "" || len(e.Subscription) > 128 || e.Event.Topic == "" {
				err = errFrame
				break
			}
			c.mu.Lock()
			ch := c.subs[e.Subscription]
			if ch != nil {
				if e.Event.Topic != subscriptionClosed && len(ch.events) < cap(ch.events) {
					ch.events <- e.Event
				} else {
					if ch.stop != nil {
						ch.stop()
					}
					close(ch.events)
					delete(c.subs, e.Subscription)
					go c.unsubscribe(e.Subscription)
				}
			}
			c.mu.Unlock()
			continue
		}
		id, parseErr := strconv.ParseUint(string(f.ID), 10, 64)
		if parseErr != nil {
			err = errFrame
			break
		}
		c.mu.Lock()
		ch := c.calls[id]
		delete(c.calls, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- response{frame: f}
		}
	}
	c.conn.close()
	c.mu.Lock()
	for _, ch := range c.calls {
		ch <- response{err: err}
	}
	for _, ch := range c.subs {
		if ch.stop != nil {
			ch.stop()
		}
		close(ch.events)
	}
	c.calls = nil
	c.subs = nil
	grace := 2 * time.Second
	if c.mutated {
		// EOF can arrive during a provider call. Give an in-flight mutation
		// and the subsequent reverse rollback their own deadline budgets.
		grace += 2 * timeout
	}
	c.mu.Unlock()
	if cmd != nil {
		timer := time.AfterFunc(grace, func() { _ = cmd.Process.Kill() })
		c.waitErr = cmd.Wait()
		timer.Stop()
		if cmd.wal != nil {
			c.waitErr = errors.Join(c.waitErr, cmd.wal.Release(context.Background(), cmd.claim))
		}
	}
	close(c.done)
}

func (c *Client) call(ctx context.Context, method string, args, dst any) error {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return err
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return err
	}
	id := c.next.Add(1)
	f := Frame{JSONRPC: "2.0", ID: strconv.AppendUint(nil, id, 10), Method: method, Params: raw}
	ch := make(chan response, 1)
	c.mu.Lock()
	if c.calls == nil {
		c.mu.Unlock()
		return io.ErrClosedPipe
	}
	if len(c.calls) >= 128 {
		c.mu.Unlock()
		return errors.New("vdp: too many pending calls")
	}
	c.calls[id] = ch
	if method == MethodWrite || method == MethodInvoke {
		c.mutated = true
	}
	c.mu.Unlock()
	if err = c.conn.send(ctx, f); err == nil {
		select {
		case r := <-ch:
			if r.err != nil {
				return r.err
			}
			if r.frame.Error != nil {
				if r.frame.Error.Code == -32601 {
					return fmt.Errorf("%w: %s", graph.ErrUnsupported, r.frame.Error.Message)
				}
				return r.frame.Error
			}
			if dst == nil {
				return nil
			}
			if method == MethodWrite || method == MethodInvoke || method == MethodRollback {
				// A malformed reply cannot prove whether the provider mutated state.
				if r.frame.Result[0] != '{' || decode(r.frame.Result, dst) != nil {
					c.conn.close()
					return errFrame
				}
				return nil
			}
			return jsonv2.Unmarshal(r.frame.Result, dst)
		case <-ctx.Done():
			err = ctx.Err()
			// A timed-out mutation has an unknown outcome. Disconnect so the
			// server restores every outstanding receipt, including this one.
			if method == MethodWrite || method == MethodInvoke || method == MethodSubscribe || method == MethodRollback {
				c.conn.close()
			}
		}
	}
	c.mu.Lock()
	delete(c.calls, id)
	c.mu.Unlock()
	return err
}

func (c *Client) Query(ctx context.Context, s graph.Selector) ([]graph.Node, error) {
	var nodes []graph.Node
	err := c.call(ctx, MethodQuery, s, &nodes)
	return nodes, err
}

func (c *Client) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	var cell graph.StateCell
	err := c.call(ctx, MethodRead, ref, &cell)
	return cell, err
}

func (c *Client) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	var effect Effect
	err := c.call(ctx, MethodWrite, w, &effect)
	return effect, err
}

func (c *Client) Invoke(ctx context.Context, a graph.Action) (graph.Effect, error) {
	var effect Effect
	err := c.call(ctx, MethodInvoke, a, &effect)
	return effect, err
}

func (c *Client) Rollback(ctx context.Context, id string) error {
	var result RollbackResult
	if err := c.call(ctx, MethodRollback, Rollback{UndoID: id}, &result); err != nil {
		return err
	}
	if !result.Restored {
		return errors.New("vdp: rollback did not restore effect")
	}
	return nil
}

func (c *Client) Subscribe(ctx context.Context, s graph.Subscription) (<-chan graph.Event, error) {
	id := strconv.FormatUint(c.next.Add(1), 10)
	ch := make(chan graph.Event, 32)
	c.mu.Lock()
	if c.subs == nil {
		c.mu.Unlock()
		return nil, io.ErrClosedPipe
	}
	if len(c.subs) >= maxSubscriptions {
		c.mu.Unlock()
		return nil, errors.New("vdp: too many subscriptions")
	}
	c.subs[id] = &clientSub{events: ch}
	c.mu.Unlock()
	if err := c.call(ctx, MethodSubscribe, Subscribe{ID: id, Filter: s}, nil); err != nil {
		c.mu.Lock()
		delete(c.subs, id)
		c.mu.Unlock()
		return nil, err
	}
	c.mu.Lock()
	if sub := c.subs[id]; sub != nil {
		sub.stop = context.AfterFunc(ctx, func() {
			c.mu.Lock()
			active := c.subs[id] != nil
			if active {
				delete(c.subs, id)
				close(ch)
			}
			c.mu.Unlock()
			if active {
				c.unsubscribe(id)
			}
		})
	}
	c.mu.Unlock()
	return ch, nil
}

func (c *Client) unsubscribe(id string) {
	_ = c.call(context.Background(), MethodUnsubscribe, Unsubscribe{ID: id}, nil)
}

func (c *Client) Close() error {
	c.once.Do(func() {
		select {
		case <-c.done:
		default:
			c.closeErr = c.call(context.Background(), MethodClose, struct{}{}, nil)
			c.conn.close()
			<-c.done
		}
		c.closeErr = errors.Join(c.closeErr, c.waitErr)
	})
	return c.closeErr
}
