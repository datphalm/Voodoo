package uia

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"runtime"
	"slices"
	"time"

	"voodoo/internal/graph"
)

type Options struct {
	ID           string
	PID          uint32
	HWND         uintptr
	Depth, Limit int
	AllowWrite   bool     `json:"-"`
	ReadValues   bool     `json:"-"`
	Journal      *Journal `json:"-"`
}

// Journal is called on the owning apartment thread. Claim must be durable
// before it returns. Release runs only after the original state is verified.
type Journal struct {
	Claim   func(context.Context, Receipt) error
	Release func(context.Context, string) error
}

type Receipt struct {
	ID           string          `json:"id"`
	PID          uint32          `json:"pid"`
	HWND         uintptr         `json:"hwnd"`
	ProcessStart uint64          `json:"processStart"`
	Node         graph.NodeID    `json:"node"`
	Action       string          `json:"action"`
	Before       json.RawMessage `json:"before"`
	After        json.RawMessage `json:"after"`
}

type backend struct {
	snapshot func(context.Context, context.Context, graph.NodeID) ([]graph.Node, error)
	change   func(context.Context, mutation) (graph.Effect, error)
	release  func() error
}

type Provider struct {
	opts     Options
	ctx      context.Context
	cancel   context.CancelFunc
	done     chan struct{}
	calls    chan request
	closeErr error
}

type mutation struct {
	action   graph.Action
	expected *uint64
	want     json.RawMessage
	undo     string
	restore  *Receipt
}

type request struct {
	ctx    context.Context
	sub    *watch
	focus  graph.NodeID
	change *mutation
	reply  chan response
}

type response struct {
	nodes  []graph.Node
	effect graph.Effect
	err    error
}

type watch struct {
	ctx      context.Context
	selector graph.Selector
	cells    map[graph.CellRef]struct{}
	events   chan graph.Event
	prev     map[graph.NodeID]graph.Node
	revision uint64
}

var _ graph.GraphProvider = (*Provider)(nil)
var ErrReadOnly = errors.New("UIA is an inspection provider")

func New(ctx context.Context, opts Options) (*Provider, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.AllowWrite || opts.ReadValues {
		if opts.PID == 0 && opts.HWND == 0 {
			return nil, errors.New("UIA control patterns require an explicit PID or HWND")
		}
		opts.ReadValues = true
	}
	if j := opts.Journal; j != nil && (!opts.AllowWrite || j.Claim == nil || j.Release == nil) {
		return nil, errors.New("UIA journal requires writable scope and both callbacks")
	}
	if opts.ID == "" {
		opts.ID = "uia"
	}
	if opts.Limit == 0 {
		opts.Limit = 256
	}
	if opts.Depth == 0 && (opts.PID != 0 || opts.HWND != 0) {
		opts.Depth = 4
	}
	if opts.Limit < 1 || opts.Limit > 4096 || opts.Depth < 0 || opts.Depth > 32 {
		return nil, errors.New("UIA depth must be 0–32 and limit 1–4096")
	}
	life, cancel := context.WithCancel(context.Background())
	p := &Provider{opts: opts, ctx: life, cancel: cancel, done: make(chan struct{}), calls: make(chan request)}
	ready := make(chan error, 1)
	go p.run(ready)
	select {
	case err := <-ready:
		if err != nil {
			p.Close()
			return nil, err
		}
		return p, nil
	case <-ctx.Done():
		p.Close()
		return nil, ctx.Err()
	}
}

func (p *Provider) ID() string               { return p.opts.ID }
func (p *Provider) Kind() graph.ProviderKind { return graph.UIA }
func (p *Provider) Close() error             { p.cancel(); <-p.done; return p.closeErr }

func (p *Provider) run(ready chan<- error) {
	defer close(p.done)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	b, err := connect(p.opts)
	ready <- err
	if err != nil {
		return
	}
	defer func() { p.closeErr = b.release() }()
	var watches []*watch
	const poll = 500 * time.Millisecond
	timer := time.NewTimer(poll)
	timer.Stop()
	defer func() {
		timer.Stop()
		for _, w := range watches {
			close(w.events)
		}
	}()
	var previous map[graph.NodeID]graph.Node
	var rev uint64
	scan := func(ctx context.Context, focus graph.NodeID) ([]graph.Node, error) {
		nodes, err := b.snapshot(ctx, p.ctx, focus)
		if err != nil {
			return nil, err
		}
		rev++
		current := previous
		if _, known := previous[focus]; runtime.GOOS != "windows" || focus == "" || previous == nil || !known && len(nodes) > 0 && len(previous) >= p.opts.Limit {
			current = make(map[graph.NodeID]graph.Node, len(nodes))
		} else if len(nodes) == 0 {
			delete(current, focus)
		}
		for i := range nodes {
			n := &nodes[i]
			last, ok := previous[n.ID]
			// Cells mirror the accessible name and cached attributes.
			n.Revision = last.Revision
			if !ok || n.Name != last.Name || n.Parent != last.Parent || n.Role != last.Role || !maps.EqualFunc(n.Attributes, last.Attributes, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
				n.Revision = rev
			}
			for j := range n.Cells {
				n.Cells[j].Revision = n.Revision
			}
			current[n.ID] = *n
		}
		previous = current
		return nodes, nil
	}
	for {
		select {
		case <-p.ctx.Done():
			return
		case req := <-p.calls:
			if m := req.change; m != nil {
				var r response
				if m.expected != nil {
					if _, r.err = scan(req.ctx, m.action.Node); r.err == nil {
						n, ok := previous[m.action.Node]
						if !ok || n.Revision != *m.expected || n.Attributes["value"] == nil {
							r.err = errors.New("UIA revision conflict")
						} else {
							m.want = n.Attributes["value"]
						}
					}
				}
				if r.err == nil {
					r.effect, r.err = b.change(req.ctx, *m)
				}
				req.reply <- r
				continue
			}
			w := req.sub
			if w != nil && len(watches) >= min(32, 8192/p.opts.Limit) {
				req.reply <- response{err: errors.New("too many UIA subscriptions")}
				continue
			}
			nodes, err := scan(req.ctx, req.focus)
			if w == nil || err != nil {
				req.reply <- response{nodes: nodes, err: err}
				continue
			}
			if _, err = w.update(nodes, rev); err == nil {
				if len(watches) == 0 {
					timer.Reset(poll)
				}
				watches = append(watches, w)
			}
			req.reply <- response{err: err}
		case <-timer.C:
			watches = slices.DeleteFunc(watches, func(w *watch) bool {
				if w.ctx.Err() == nil {
					return false
				}
				close(w.events)
				return true
			})
			if len(watches) == 0 {
				continue
			}
			var focus graph.NodeID
			if len(watches) == 1 && len(watches[0].cells) == 1 && watches[0].selector.CSS == "" {
				for cell := range watches[0].cells {
					focus = cell.Node
				}
			}
			nodes, err := scan(p.ctx, focus)
			watches = slices.DeleteFunc(watches, func(w *watch) bool {
				if err != nil || !w.emit(nodes, rev) {
					close(w.events)
					return true
				}
				return false
			})
			if len(watches) != 0 {
				timer.Reset(poll)
			}
		}
	}
}

func (p *Provider) snapshot(ctx context.Context, w *watch, focus graph.NodeID) ([]graph.Node, error) {
	req := request{ctx: ctx, sub: w, focus: focus, reply: make(chan response, 1)}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	case p.calls <- req:
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, p.ctx.Err()
	case r := <-req.reply:
		return r.nodes, r.err
	}
}

func (p *Provider) Query(ctx context.Context, s graph.Selector) ([]graph.Node, error) {
	nodes, err := p.snapshot(ctx, nil, "")
	if err != nil {
		return nil, err
	}
	nodes, err = graph.Filter(nodes, s)
	for i := range nodes {
		nodes[i] = clone(nodes[i])
	}
	return nodes, err
}

func clone(n graph.Node) graph.Node {
	attrs := make(graph.AttributeMap, len(n.Attributes))
	for k, v := range n.Attributes {
		attrs[k] = bytes.Clone(v)
	}
	n.Attributes = attrs
	n.Cells = slices.Clone(n.Cells)
	for i := range n.Cells {
		n.Cells[i].Value = bytes.Clone(n.Cells[i].Value)
	}
	n.Actions = slices.Clone(n.Actions)
	for i := range n.Actions {
		n.Actions[i].Schema = bytes.Clone(n.Actions[i].Schema)
	}
	return n
}

func (p *Provider) find(ctx context.Context, id graph.NodeID) (graph.Node, error) {
	nodes, err := p.snapshot(ctx, nil, id)
	if err != nil {
		return graph.Node{}, err
	}
	for _, n := range nodes {
		if n.ID == id {
			return n, nil
		}
	}
	return graph.Node{}, fmt.Errorf("UIA node %q not found", id)
}

func (p *Provider) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	n, err := p.find(ctx, ref.Node)
	if err != nil {
		return graph.StateCell{}, err
	}
	for _, c := range n.Cells {
		if c.Name == ref.Name {
			c.Value = bytes.Clone(c.Value)
			return c, nil
		}
	}
	return graph.StateCell{}, fmt.Errorf("UIA cell %q not found", ref.Name)
}

func (p *Provider) Invoke(ctx context.Context, action graph.Action) (graph.Effect, error) {
	if action.Name != "inspect" {
		if action.Name == "set-value" && p.opts.AllowWrite {
			arg := bytes.TrimSpace(action.Args)
			if len(arg) > 0 && arg[0] == '{' {
				var fields map[string]json.RawMessage
				if json.Unmarshal(arg, &fields) != nil || len(fields) != 1 || fields["value"] == nil {
					return graph.Effect{}, errors.New("UIA set-value expects a string or a value field")
				}
				action.Args = fields["value"]
			}
		}
		return p.mutate(ctx, mutation{action: action})
	}
	n, err := p.find(ctx, action.Node)
	if err != nil {
		return graph.Effect{}, err
	}
	value, err := json.Marshal(n)
	return graph.Effect{Value: value}, err
}

func (p *Provider) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	if !p.opts.AllowWrite || w.Cell.Name != "value" {
		return graph.Effect{}, ErrReadOnly
	}
	return p.mutate(ctx, mutation{action: graph.Action{Node: w.Cell.Node, Name: "set-value", Args: w.Value}, expected: w.Expected})
}

func (p *Provider) Rollback(ctx context.Context, id string) error {
	_, err := p.mutate(ctx, mutation{undo: id})
	return err
}

func (p *Provider) mutate(ctx context.Context, change mutation) (graph.Effect, error) {
	if !p.opts.AllowWrite {
		return graph.Effect{}, ErrReadOnly
	}
	req := request{ctx: ctx, change: &change, reply: make(chan response, 1)}
	select {
	case <-p.ctx.Done():
		return graph.Effect{}, p.ctx.Err()
	case <-ctx.Done():
		return graph.Effect{}, ctx.Err()
	case p.calls <- req:
	}
	// Once a mutation is accepted, its receipt must survive caller cancellation.
	r := <-req.reply
	return r.effect, r.err
}

func (p *Provider) Subscribe(ctx context.Context, s graph.Subscription) (<-chan graph.Event, error) {
	if len(s.Topics) > 0 && !slices.Contains(s.Topics, "graph.changed") && !slices.Contains(s.Topics, "*") {
		return nil, errors.New("UIA only emits graph.changed")
	}
	if len(s.Cells) > 4096 {
		return nil, errors.New("too many UIA cell filters")
	}
	s.Selector.Attributes = maps.Clone(s.Selector.Attributes)
	for k, v := range s.Selector.Attributes {
		s.Selector.Attributes[k] = bytes.Clone(v)
	}
	w := &watch{ctx: ctx, selector: s.Selector, events: make(chan graph.Event, 2)}
	if len(s.Cells) != 0 {
		w.cells = make(map[graph.CellRef]struct{}, len(s.Cells))
		for _, ref := range s.Cells {
			w.cells[ref] = struct{}{}
		}
	}
	if _, err := p.snapshot(ctx, w, ""); err != nil {
		return nil, err
	}
	return w.events, nil
}

func (w *watch) emit(nodes []graph.Node, rev uint64) bool {
	event, err := w.update(nodes, rev)
	if err != nil || w.ctx.Err() != nil {
		return false
	}
	if event.Diff == nil {
		return true
	}
	select {
	case w.events <- event:
		return true
	default:
		return false
	}
}

func (w *watch) update(nodes []graph.Node, rev uint64) (graph.Event, error) {
	nodes, err := graph.Filter(nodes, w.selector)
	if err != nil {
		return graph.Event{}, err
	}
	d := graph.GraphDiff{From: w.revision, To: rev}
	now := make(map[graph.NodeID]graph.Node, len(nodes))
	for _, n := range nodes {
		old, ok := w.prev[n.ID]
		if len(w.cells) > 0 {
			changed, matched := false, false
			for _, c := range n.Cells {
				if _, ok := w.cells[graph.CellRef{Node: n.ID, Name: c.Name}]; !ok {
					continue
				}
				matched = true
				changed = changed || !slices.ContainsFunc(old.Cells, func(prev graph.StateCell) bool { return prev.Name == c.Name && bytes.Equal(prev.Value, c.Value) })
			}
			if !matched {
				continue
			}
			// A watched cell can disappear while another still matches.
			if !changed {
				for _, prev := range old.Cells {
					if _, watched := w.cells[graph.CellRef{Node: n.ID, Name: prev.Name}]; watched &&
						!slices.ContainsFunc(n.Cells, func(c graph.StateCell) bool { return c.Name == prev.Name }) {
						changed = true
						break
					}
				}
			}
			if !changed {
				now[n.ID] = n
				continue
			}
		}
		now[n.ID] = n
		if w.prev == nil {
			continue
		}
		if !ok {
			d.Added = append(d.Added, clone(n))
		} else if n.Revision != old.Revision {
			d.Updated = append(d.Updated, clone(n))
		}
	}
	for id := range w.prev {
		if _, ok := now[id]; !ok {
			d.Removed = append(d.Removed, id)
		}
	}
	w.prev = now
	if w.revision != 0 && len(d.Added)+len(d.Updated)+len(d.Removed) == 0 {
		return graph.Event{}, nil
	}
	w.revision = rev
	slices.Sort(d.Removed)
	return graph.Event{Sequence: rev, Topic: "graph.changed", Diff: &d}, nil
}
