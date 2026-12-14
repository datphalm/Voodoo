package graph

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
)

type subscriber struct {
	Subscription
	groups [][]step
	ids    map[NodeID]bool
	queue  chan Event
	stop   func() bool
}

func (r *Registry) Subscribe(ctx context.Context, filter Subscription) (<-chan Event, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := &subscriber{Subscription: filter, queue: make(chan Event, 16)}
	s.Cells = slices.Clone(filter.Cells)
	s.Topics = slices.Clone(filter.Topics)
	s.Selector.Attributes = maps.Clone(filter.Selector.Attributes)
	for k, v := range s.Selector.Attributes {
		s.Selector.Attributes[k] = bytes.Clone(v)
	}
	if s.filtered() {
		var err error
		s.groups, err = parseSelector(filter.Selector.CSS)
		if err != nil {
			return nil, err
		}
		if _, err := r.Refresh(ctx); err != nil {
			return nil, err
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sources == nil {
		return nil, ErrClosed
	}
	if len(r.subs) >= 128 {
		return nil, errors.New("graph: too many subscribers")
	}
	s.updateIDs(r.snapshot)
	r.subs[s] = struct{}{}
	s.stop = context.AfterFunc(ctx, func() {
		r.mu.Lock()
		r.dropLocked(s)
		r.mu.Unlock()
	})
	return s.queue, nil
}

func (r *Registry) dropLocked(s *subscriber) {
	if _, ok := r.subs[s]; ok {
		s.stop()
		delete(r.subs, s)
		close(s.queue)
	}
}

func (s *subscriber) filtered() bool {
	q := s.Selector
	return q.CSS != "" || q.Provider != "" || q.Kind != "" || len(q.Attributes) > 0
}

func (s *subscriber) updateIDs(snapshot map[NodeID]Node) {
	if !s.filtered() {
		return
	}
	// The registry lock is held. A single term needs neither a document
	// copy nor ancestor traversal. Keep the old ID set intact for diff.
	if len(s.groups) == 0 || len(s.groups) == 1 && len(s.groups[0]) == 1 {
		s.ids = make(map[NodeID]bool, len(s.ids))
		for id, n := range snapshot {
			if (len(s.groups) == 0 || s.groups[0][0].matches(&n)) && matchesSelector(&n, s.Selector) {
				s.ids[id] = true
			}
		}
		return
	}
	nodes := make([]Node, 0, len(snapshot))
	for _, n := range snapshot {
		nodes = append(nodes, n)
	}
	matches := filter(nodes, s.Selector, s.groups)
	s.ids = make(map[NodeID]bool, len(matches))
	for _, n := range matches {
		s.ids[n.ID] = true
	}
}

func (s *subscriber) accepts(e Event) bool {
	if len(s.Cells) > 0 && !slices.Contains(s.Cells, CellRef{Node: e.Node, Name: e.Cell}) {
		return false
	}
	if len(s.Topics) == 0 {
		return true
	}
	for _, t := range s.Topics {
		if t == e.Topic || strings.HasSuffix(t, "*") && strings.HasPrefix(e.Topic, t[:len(t)-1]) {
			return true
		}
	}
	return false
}

func cloneEvent(e Event) Event {
	e.Data = bytes.Clone(e.Data)
	if d := e.Diff; d != nil {
		c := *d
		c.Added = slices.Clone(c.Added)
		c.Updated = slices.Clone(c.Updated)
		c.Removed = slices.Clone(c.Removed)
		for i := range c.Added {
			c.Added[i] = cloneNode(c.Added[i])
		}
		for i := range c.Updated {
			c.Updated[i] = cloneNode(c.Updated[i])
		}
		e.Diff = &c
	}
	return e
}

func (r *Registry) receive(src *source, e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p := src.p
	if r.sources[p.ID()] != src {
		return
	}
	e.Node = scope(p.ID(), e.Node)
	if e.Diff == nil {
		r.deliverLocked(e, p)
		return
	}
	var d GraphDiff
	for _, batch := range [][]Node{e.Diff.Added, e.Diff.Updated} {
		for _, n := range batch {
			if n.ID == "" {
				continue
			}
			v := scoped(p, n)
			if _, ok := r.snapshot[v.ID]; ok {
				d.Updated = append(d.Updated, v)
			} else {
				d.Added = append(d.Added, v)
			}
			r.snapshot[v.ID] = v
		}
	}
	for _, id := range e.Diff.Removed {
		key := scope(p.ID(), id)
		delete(r.snapshot, key)
		d.Removed = append(d.Removed, key)
	}
	r.changedLocked(&d)
}

func (r *Registry) changedLocked(d *GraphDiff) {
	d.From = r.revision
	r.revision++
	r.epoch++
	d.To = r.revision
	r.deliverLocked(Event{Topic: "graph.changed", Diff: d}, nil)
}

func (r *Registry) deliverLocked(e Event, p GraphProvider) {
	r.sequence++
	e.Sequence = r.sequence
	if r.outbound != nil {
		select {
		case r.outbound <- cloneEvent(e):
		default:
		}
	}
	for s := range r.subs {
		out := e
		if e.Diff != nil {
			old := s.ids
			s.updateIDs(r.snapshot)
			if !s.accepts(e) {
				continue
			}
			if s.ids != nil {
				out.Diff = s.diff(e.Diff, old, r.snapshot)
				if out.Diff == nil {
					continue
				}
			}
		} else if !s.accepts(e) || (s.Selector.CSS != "" || len(s.Selector.Attributes) > 0) && !s.ids[e.Node] || s.Selector.Provider != "" && s.Selector.Provider != p.ID() || s.Selector.Kind != "" && s.Selector.Kind != p.Kind() {
			continue
		}
		// An event gap invalidates a subscriber's snapshot. Reconnect and
		// resnapshot instead of blocking unrelated providers behind a slow sink.
		select {
		case s.queue <- cloneEvent(out):
		default:
			r.dropLocked(s)
		}
	}
}

func (s *subscriber) diff(d *GraphDiff, old map[NodeID]bool, snapshot map[NodeID]Node) *GraphDiff {
	filtered := GraphDiff{From: d.From, To: d.To}

	for _, id := range slices.Sorted(maps.Keys(s.ids)) {
		if !old[id] {
			filtered.Added = append(filtered.Added, snapshot[id])
		}
	}
	for _, n := range d.Updated {
		if old[n.ID] && s.ids[n.ID] {
			filtered.Updated = append(filtered.Updated, n)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(old)) {
		if !s.ids[id] {
			filtered.Removed = append(filtered.Removed, id)
		}
	}
	if len(filtered.Added)+len(filtered.Updated)+len(filtered.Removed) == 0 {
		return nil
	}
	return &filtered
}
