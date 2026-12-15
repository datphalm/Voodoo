package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

const node = "workspace/counter"

var rollbackDelay = flag.Duration("rollback-delay", 0, "simulate delayed cleanup")

type counter struct {
	mu       sync.Mutex
	value    int64
	rev      uint64
	receipts map[string]int64
	watchers map[chan graph.Event]graph.Subscription
}

func (*counter) ID() string               { return "test-driver" }
func (*counter) Kind() graph.ProviderKind { return graph.VDP }

func (c *counter) current() graph.StateCell {
	return graph.StateCell{Name: "count", Value: strconv.AppendInt(nil, c.value, 10), Writable: true, Revision: c.rev}
}

func (c *counter) Query(_ context.Context, s graph.Selector) ([]graph.Node, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return graph.Filter([]graph.Node{{
		ID: node, Provider: c.ID(), Kind: c.Kind(), Role: "counter", Name: "Counter",
		Attributes: graph.AttributeMap{"unit": json.RawMessage("\"items\"")},
		Actions:    []graph.ActionSpec{{Name: "increment", Reversible: true}},
		Cells:      []graph.StateCell{c.current()}, Revision: c.rev,
	}}, s)
}

func (c *counter) Read(_ context.Context, ref graph.CellRef) (graph.StateCell, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ref.Node != node || ref.Name != "count" {
		return graph.StateCell{}, errors.New("unknown cell")
	}
	return c.current(), nil
}

func (c *counter) set(n int64) graph.Effect {
	c.rev++
	undo := fmt.Sprintf("receipt/%d", c.rev)
	c.receipts[undo] = c.value
	c.value = n
	c.publish()
	return graph.Effect{Value: c.current().Value, UndoID: undo}
}

func (c *counter) Write(_ context.Context, w graph.Write) (graph.Effect, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	var n int64
	if w.Cell.Node != node || w.Cell.Name != "count" || json.Unmarshal(w.Value, &n) != nil {
		return graph.Effect{}, errors.New("invalid write")
	}
	if w.Expected != nil && *w.Expected != c.rev {
		return graph.Effect{}, errors.New("revision changed")
	}
	return c.set(n), nil
}

func (c *counter) Invoke(_ context.Context, a graph.Action) (graph.Effect, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a.Node != node || a.Name != "increment" {
		return graph.Effect{}, errors.New("unknown action")
	}
	return c.set(c.value + 1), nil
}

func (c *counter) Rollback(ctx context.Context, id string) error {
	if *rollbackDelay > 0 {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(*rollbackDelay):
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	n, ok := c.receipts[id]
	if !ok {
		return errors.New("unknown receipt")
	}
	c.value = n
	c.rev++
	delete(c.receipts, id)
	c.publish()
	return nil
}

func (c *counter) Subscribe(ctx context.Context, s graph.Subscription) (<-chan graph.Event, error) {
	nodes, err := c.Query(ctx, s.Selector)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan graph.Event, 16)
	if len(nodes) > 0 {
		c.watchers[ch] = s
	}
	context.AfterFunc(ctx, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		delete(c.watchers, ch)
		close(ch)
	})
	return ch, nil
}

func (c *counter) publish() {
	e := graph.Event{Sequence: c.rev, Topic: "state.changed", Cell: "count", Node: node, Data: c.current().Value}
	for ch, s := range c.watchers {
		if len(s.Cells) > 0 && !slices.Contains(s.Cells, graph.CellRef{Node: node, Name: "count"}) || len(s.Topics) > 0 && !slices.Contains(s.Topics, e.Topic) {
			continue
		}
		select {
		case ch <- e:
		default:
		}
	}
}

func (c *counter) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.value != 0 || len(c.receipts) != 0 {
		return fmt.Errorf("incomplete rollback: count=%d receipts=%d", c.value, len(c.receipts))
	}
	return nil
}

func run() error {
	pipe := flag.String("pipe", "", "VDP named pipe (default stdio)")
	checkEnv := flag.String("check-env", "", "verify child ownership and credential isolation")
	flag.Parse()
	h, err := vdp.SessionFromEnv()
	if err != nil {
		return err
	}
	if *checkEnv != "" {
		for _, name := range []string{"VOODOO_RELAY_TOKEN", "VOODOO_SIDECAR_TOKEN", "VOODOO_DRIVER_DIR"} {
			if _, ok := os.LookupEnv(name); ok {
				return errors.New("inherited host configuration")
			}
		}
		if h.Session == "parent" || h.Token == "parent-secret-credential" ||
			(os.Getenv("VOODOO_VDP_OWNED") == "1") != (*checkEnv == "owned") {
			return errors.New("inherited session or wrong ownership")
		}
	}
	c := &counter{receipts: make(map[string]int64), watchers: make(map[chan graph.Event]graph.Subscription)}
	var caps []vdp.Capability
	for _, name := range []string{vdp.MethodQuery, vdp.MethodRead, vdp.MethodWrite, vdp.MethodInvoke, vdp.MethodSubscribe, vdp.MethodRollback} {
		caps = append(caps, vdp.Capability{Name: name, Version: 1})
	}
	if *pipe != "" {
		return vdp.ServePipe(context.Background(), *pipe, h, c, caps)
	}
	return vdp.ServeStdio(context.Background(), h, c, caps)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
