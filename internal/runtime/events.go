package runtime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"voodoo/internal/graph"
)

func (s *Stack) Dispatch(ctx context.Context, e graph.Event) error {
	if ctx.Value(s) != nil {
		return errors.New("recursive dispatch")
	}
	if strings.HasPrefix(e.Topic, "bus:") {
		e.Topic = "bus." + e.Topic[4:]
	}
	if strings.HasPrefix(e.Topic, "bus.") {
		e.Cell = ""
		e.Diff = nil
	}
	if e.Topic != "graph.changed" && !(e.Topic == "state.changed" && e.Cell != "") && !strings.HasPrefix(e.Topic, "bus.") {
		return errors.New("expected graph, bus or cell event")
	}
	if len(e.Data) > 1<<20 || len(e.Topic) > 256 || len(e.Cell) > 256 || len(e.Data) > 0 && !json.Valid(e.Data) {
		return errors.New("invalid or oversized event")
	}
	var errs []error
	for _, m := range s.snapshot() {
		if err := s.fire(ctx, m, e); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

func (s *Stack) fire(ctx context.Context, m *installed, e graph.Event) error {
	matches := func(r *reaction) bool {
		return r.Trigger == e.Topic || r.Trigger == "uia.changed" && e.Topic == "graph.changed" || e.Cell != "" && r.Trigger == "cell:"+e.Cell
	}
	first := 0
	for first < len(m.rules) && !matches(&m.rules[first]) {
		first++
	}
	if first == len(m.rules) {
		return nil
	}
	m.run.Lock()
	defer m.run.Unlock()
	if m.draining.Load() || m.ctx.Err() != nil {
		return nil
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	call, cancel := context.WithCancel(context.WithValue(ctx, s, true))
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	for i := first; i < len(m.rules); i++ {
		r := &m.rules[i]
		if !matches(r) {
			continue
		}
		perNode := r.Trigger == "uia.changed" || r.when.op != "" || r.Selector != "" || r.args.Node == "" && strings.HasPrefix(r.Action, "graph.") || r.Action == "bus.publish" && r.args.Data == nil
		if e.Diff != nil && e.Node == "" && e.Topic == "graph.changed" && perNode {
			for _, nodes := range [][]graph.Node{e.Diff.Added, e.Diff.Updated} {
				for _, n := range nodes {
					raw, err := json.Marshal(n)
					if err != nil {
						return err
					}
					if err = s.react(call, m, r, graph.Event{Topic: e.Topic, Node: n.ID, Data: raw, Sequence: e.Sequence}); err != nil {
						return err
					}
				}
			}
			if r.Action == "bus.publish" && r.when.op == "" && r.Selector == "" {
				for _, id := range e.Diff.Removed {
					if err := s.react(call, m, r, graph.Event{Topic: e.Topic, Node: id, Sequence: e.Sequence}); err != nil {
						return err
					}
				}
			}
			continue
		}
		if err := s.react(call, m, r, e); err != nil {
			return err
		}
	}
	return nil
}

func (s *Stack) react(ctx context.Context, m *installed, r *reaction, e graph.Event) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.Trigger == "uia.changed" {
		if !strings.HasPrefix(string(e.Node), "uia/") {
			return nil
		}
		e.Topic = r.Trigger
	}
	if r.Transform != "" {
		data, err := transform(r.Transform, e.Data)
		if err != nil {
			return fmt.Errorf("%s/%s: %w", m.meta.ID, r.Name, err)
		}
		e.Data = data
	}
	if !r.when.matches(e) {
		return nil
	}
	if r.Selector != "" && r.Action == "bus.publish" {
		if e.Node == "" {
			return nil
		}
		nodes, err := s.host.Graph.Query(ctx, graph.Selector{CSS: r.Selector})
		if err != nil {
			return err
		}
		if !slices.ContainsFunc(nodes, func(n graph.Node) bool { return n.ID == e.Node }) {
			return nil
		}
	}
	if len(m.journal) >= 4096 {
		return errors.New("mod rollback journal full")
	}
	undo, err := s.execute(ctx, m, r, e)
	if undo != nil {
		m.journal = append(m.journal, undo)
	}
	if err != nil {
		return fmt.Errorf("%s/%s: %w", m.meta.ID, r.Name, err)
	}
	return nil
}

func (s *Stack) subscribe(m *installed) error {
	var graphEvents, cells bool
	for _, r := range m.rules {
		graphEvents = graphEvents || r.Trigger == "graph.changed" || r.Trigger == "uia.changed"
		cells = cells || strings.HasPrefix(r.Trigger, "cell:")
	}
	if !graphEvents && !cells {
		return nil
	}
	var providers []graph.GraphProvider
	seen := make(map[string]bool)
	if s.host.Graph != nil && (graphEvents || len(m.drivers) == 0 || m.gate.Require("graph") == nil) {
		providers = append(providers, s.host.Graph)
	}
	if cells {
		for _, p := range m.drivers {
			providers = append(providers, p)
		}
	}
	for _, provider := range providers {
		if seen[provider.ID()] {
			continue
		}
		seen[provider.ID()] = true
		ch, err := provider.Subscribe(m.ctx, graph.Subscription{})
		if err != nil {
			return fmt.Errorf("subscribe %s: %w", provider.ID(), err)
		}
		if ch == nil {
			return errors.New("provider returned no event stream")
		}
		m.workers.Go(func() {
			for {
				select {
				case <-m.ctx.Done():
					return
				case e, ok := <-ch:
					if !ok || m.ctx.Err() != nil {
						return
					}
					// A provider cannot forge apply, timer, or bus events.
					if e.Topic != "graph.changed" {
						if e.Cell == "" {
							continue
						}
						e.Topic = "state.changed"
					}
					if len(e.Data) > 1<<20 || len(e.Data) > 0 && !json.Valid(e.Data) {
						s.report(errors.New("invalid or oversized provider event"))
						continue
					}
					s.report(s.fire(m.ctx, m, e))
				}
			}
		})
	}
	return nil
}

// One timer per mod, including when several rules share an interval.
func (m *installed) startTimers(s *Stack) {
	now := time.Now()
	type tick struct {
		topic string
		every time.Duration
		due   time.Time
	}
	var schedule []tick
	var next time.Time
	for _, r := range m.rules {
		if r.every == 0 || slices.ContainsFunc(schedule, func(t tick) bool { return t.topic == r.Trigger }) {
			continue
		}
		due := now.Add(r.every)
		schedule = append(schedule, tick{r.Trigger, r.every, due})
		if next.IsZero() || due.Before(next) {
			next = due
		}
	}
	if len(schedule) == 0 {
		return
	}
	m.workers.Go(func() {
		timer := time.NewTimer(time.Until(next))
		defer timer.Stop()
		for {
			select {
			case <-m.ctx.Done():
				return
			case now = <-timer.C:
				next = time.Time{}
				for i := range schedule {
					item := &schedule[i]
					if !item.due.After(now) {
						s.report(s.fire(m.ctx, m, graph.Event{Topic: item.topic}))
						item.due = time.Now().Add(item.every)
					}
					if next.IsZero() || item.due.Before(next) {
						next = item.due
					}
				}
				timer.Reset(time.Until(next))
			}
		}
	})
}
