package android

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

type Driver struct {
	mu                   sync.Mutex
	address, serial, pkg string
	input, closed        bool
	next, revision       uint64
	last                 map[graph.NodeID]observation
	pending              []receipt
}

type observation struct {
	checked, writable bool
	role              string
	revision          uint64
}

type receipt struct {
	id, claim    string
	node, parent graph.NodeID
	role         string
	before       bool
}

func (*Driver) ID() string               { return "android" }
func (*Driver) Kind() graph.ProviderKind { return graph.VDP }
func (*Driver) Subscribe(context.Context, graph.Subscription) (<-chan graph.Event, error) {
	return nil, graph.ErrUnsupported
}

func (d *Driver) hierarchy(ctx context.Context) ([]element, error) {
	data, err := d.exchange(ctx, "shell:uiautomator dump /dev/tty")
	if err != nil {
		return nil, err
	}
	controls, err := d.parseUI(data)
	if err != nil {
		return nil, err
	}
	// Two observed toggles invalidate the old revision even when the value matches.
	current := make(map[graph.NodeID]observation, len(d.last))
	for i := range controls {
		e := &controls[i]
		if len(e.Cells) == 0 {
			continue
		}
		prior := d.last[e.ID]
		if prior.role != e.Role || prior.checked != e.checked || prior.writable != e.Cells[0].Writable {
			d.revision++
			prior = observation{e.checked, e.Cells[0].Writable, e.Role, d.revision}
		}
		e.Revision, e.Cells[0].Revision = prior.revision, prior.revision
		current[e.ID] = prior
	}
	d.last = current
	return controls, nil
}

func (d *Driver) Query(ctx context.Context, s graph.Selector) ([]graph.Node, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.closed {
		return nil, graph.ErrClosed
	}
	if _, err := graph.Filter(nil, s); err != nil {
		return nil, err
	}
	nodes, err := d.devices(ctx)
	if err != nil {
		return nil, err
	}
	if d.serial != "" {
		controls, err := d.hierarchy(ctx)
		if err != nil {
			return nil, err
		}
		for i := range controls {
			nodes = append(nodes, controls[i].Node)
		}
		nodes = append(nodes, d.webviews(ctx, nodes[0].ID)...)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return graph.Filter(nodes, s)
}

func (d *Driver) control(ctx context.Context, id graph.NodeID) (element, error) {
	if d.closed {
		return element{}, graph.ErrClosed
	}
	if d.serial == "" {
		return element{}, graph.ErrUnsupported
	}
	nodes, err := d.hierarchy(ctx)
	if err != nil {
		return element{}, err
	}
	for _, e := range nodes {
		if e.ID == id && len(e.Cells) == 1 {
			return e, nil
		}
	}
	return element{}, errors.New("android: control unavailable")
}

func (d *Driver) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ref.Name != "checked" {
		return graph.StateCell{}, graph.ErrUnsupported
	}
	e, err := d.control(ctx, ref.Node)
	if err != nil {
		return graph.StateCell{}, err
	}
	return e.Cells[0], nil
}

func (d *Driver) Invoke(ctx context.Context, a graph.Action) (graph.Effect, error) {
	if a.Name != "toggle" || len(a.Args) != 0 && string(a.Args) != "{}" && string(a.Args) != "null" {
		return graph.Effect{}, graph.ErrUnsupported
	}
	return d.change(ctx, a.Node, nil, nil)
}

func (d *Driver) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	value := string(bytes.TrimSpace(w.Value))
	if w.Cell.Name != "checked" || value != "true" && value != "false" {
		return graph.Effect{}, graph.ErrUnsupported
	}
	desired := value == "true"
	return d.change(ctx, w.Cell.Node, &desired, w.Expected)
}

func (d *Driver) change(ctx context.Context, id graph.NodeID, desired *bool, expected *uint64) (graph.Effect, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.input || len(d.pending) >= 4096 {
		return graph.Effect{}, graph.ErrUnsupported
	}
	e, err := d.control(ctx, id)
	if err != nil {
		return graph.Effect{}, err
	}
	if !e.Cells[0].Writable || expected != nil && e.Revision != *expected {
		return graph.Effect{}, errors.New("android: read-only or stale control")
	}
	if desired != nil && *desired == e.checked {
		return graph.Effect{Value: e.Cells[0].Value}, nil
	}
	// Record intent before sending input. A lost reply can still mean the tap ran.
	d.next++
	r := receipt{id: strconv.FormatUint(d.next, 10), node: id, parent: e.Parent, role: e.Role, before: e.checked}
	if err := d.prepare(ctx, &r); err != nil {
		return graph.Effect{}, err
	}
	d.pending = append(d.pending, r)
	effect := graph.Effect{UndoID: r.id}
	if err := d.tap(ctx, e); err != nil {
		if restoreErr := d.restore(ctx, r); restoreErr != nil {
			return effect, errors.Join(err, restoreErr)
		}
		return graph.Effect{}, err
	}
	effect.Value = json.RawMessage(strconv.FormatBool(!e.checked))
	return effect, nil
}

func (d *Driver) tap(ctx context.Context, e element) error {
	data, err := d.exchange(ctx, fmt.Sprintf("shell:input tap %d %d", e.x, e.y))
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(data)) != 0 {
		return errors.New("android: input failed")
	}
	after, err := d.control(ctx, e.ID)
	if err != nil {
		return err
	}
	if after.Role != e.Role || after.Parent != e.Parent || after.checked == e.checked || !after.Cells[0].Writable {
		return errors.New("android: toggle could not be verified")
	}
	return nil
}

func (d *Driver) restoreControl(ctx context.Context, r receipt) error {
	e, err := d.control(ctx, r.node)
	if err != nil {
		return err
	}
	if e.Role != r.role || r.parent != e.Parent || !e.Cells[0].Writable {
		return errors.New("android: original control no longer writable")
	}
	if e.checked != r.before {
		return d.tap(ctx, e)
	}
	return nil
}

func (d *Driver) restore(ctx context.Context, r receipt) error {
	if err := d.restoreControl(ctx, r); err != nil {
		return err
	}
	if r.claim != "" {
		if err := journal.Default().Release(ctx, r.claim); err != nil {
			return err
		}
	}
	d.pending = d.pending[:len(d.pending)-1]
	return nil
}

func (d *Driver) Rollback(ctx context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	n := len(d.pending)
	if n == 0 || id != d.pending[n-1].id {
		return errors.New("android: roll back most recent change first")
	}
	return d.restore(ctx, d.pending[n-1])
}

func (d *Driver) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for len(d.pending) > 0 {
		if err := d.restore(ctx, d.pending[len(d.pending)-1]); err != nil {
			return err
		}
	}
	d.closed = true
	return nil
}
