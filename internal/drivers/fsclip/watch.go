package fsclip

import (
	"bytes"
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"voodoo/internal/graph"
)

type watch struct {
	graph.Subscription
	seen     map[graph.NodeID]uint64
	events   chan graph.Event
	stop     func() bool
	revision uint64
}

func (d *Driver) Subscribe(ctx context.Context, filter graph.Subscription) (<-chan graph.Event, error) {
	if _, err := graph.Filter(nil, filter.Selector); err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if len(d.watchers) >= 64 || len(filter.Cells) > 256 || len(filter.Topics) > 64 {
		return nil, errors.New("fsclip: subscription limit")
	}
	if err := d.refresh(ctx); err != nil {
		return nil, err
	}
	filter.Topics = slices.Clone(filter.Topics)
	filter.Cells = slices.Clone(filter.Cells)
	filter.Selector.Attributes = maps.Clone(filter.Selector.Attributes)
	for k, v := range filter.Selector.Attributes {
		filter.Selector.Attributes[k] = bytes.Clone(v)
	}
	w := &watch{Subscription: filter, seen: make(map[graph.NodeID]uint64), events: make(chan graph.Event, 32)}
	for id, s := range d.current {
		if nodes, _ := graph.Filter([]graph.Node{d.node(id, s)}, w.Selector); len(nodes) > 0 {
			w.seen[id] = s.revision
		}
	}
	if len(d.watchers) == 0 {
		poll, stop := context.WithCancel(context.Background())
		d.cancel = stop
		prev := d.current
		d.wg.Go(func() { d.poll(poll, prev) })
	}
	d.watchers[w] = struct{}{}
	w.stop = context.AfterFunc(ctx, func() {
		d.mu.Lock()
		defer d.mu.Unlock()
		d.drop(w)
	})
	return w.events, nil
}

func (d *Driver) drop(w *watch) {
	if _, ok := d.watchers[w]; !ok {
		return
	}
	delete(d.watchers, w)
	w.stop()
	close(w.events)
	if len(d.watchers) == 0 {
		d.cancel()
	}
}

// Two equal observations debounce editor save bursts, independently per file.
func (d *Driver) poll(ctx context.Context, prev map[graph.NodeID]sample) {
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		d.mu.Lock()
		if d.refresh(ctx) == nil {
			for id, s := range d.current {
				if prev[id].revision == s.revision {
					d.emit(id, s)
				}
			}
			for w := range d.watchers {
				for id := range w.seen {
					if prev[id].revision == 0 && d.current[id].revision == 0 {
						d.emit(id, sample{})
					}
				}
			}
			prev = d.current
		}
		d.mu.Unlock()
	}
}

func (d *Driver) emit(id graph.NodeID, s sample) {
	for w := range d.watchers {
		old, known := w.seen[id]
		// Filters depend only on stable node metadata: ID, filename and role.
		if known && old == 0 {
			if s.revision == 0 {
				delete(w.seen, id)
			}
			continue
		}
		if old == s.revision {
			continue
		}
		var diff graph.GraphDiff
		var cells []graph.StateCell
		if s.revision != 0 {
			n := d.node(id, s)
			if nodes, _ := graph.Filter([]graph.Node{n}, w.Selector); len(nodes) > 0 {
				w.seen[id] = s.revision
				cells = n.Cells
				if old == 0 {
					diff.Added = nodes
				} else {
					diff.Updated = nodes
				}
			}
		}
		if cells == nil {
			if old == 0 {
				w.seen[id] = 0
				continue
			}
			delete(w.seen, id)
			diff.Removed = []graph.NodeID{id}
		}
		diff.From, diff.To = w.revision, w.revision+1
		w.revision++
		if !d.send(w, graph.Event{Topic: "graph.changed", Diff: &diff}) {
			continue
		}
		for _, c := range cells {
			if !d.send(w, graph.Event{Topic: "state.changed", Cell: c.Name, Node: id, Data: bytes.Clone(c.Value)}) {
				break
			}
		}
	}
}

func (d *Driver) send(w *watch, e graph.Event) bool {
	if len(w.Cells) > 0 && !slices.Contains(w.Cells, graph.CellRef{Node: e.Node, Name: e.Cell}) {
		return true
	}
	if len(w.Topics) > 0 && !slices.ContainsFunc(w.Topics, func(t string) bool {
		return t == e.Topic || strings.HasSuffix(t, "*") && strings.HasPrefix(e.Topic, t[:len(t)-1])
	}) {
		return true
	}
	d.sequence++
	e.Sequence = d.sequence
	select {
	case w.events <- e:
		return true
	default:
		d.drop(w)
		return false
	}
}
