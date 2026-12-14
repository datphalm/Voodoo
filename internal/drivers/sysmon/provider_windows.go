//go:build windows

package sysmon

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"voodoo/internal/graph"
)

type monitor struct {
	mu sync.Mutex
	process
	interval      time.Duration
	last          sample
	revision, seq uint64
	subs          map[chan graph.Event]*subscription
	stop          chan struct{}
	workers       sync.WaitGroup
}

func New(pid int, interval time.Duration) (graph.GraphProvider, error) {
	if pid <= 0 || uint64(pid) > 1<<32-1 || interval < 100*time.Millisecond || interval > time.Minute {
		return nil, errors.New("sysmon: expected a positive PID and interval of 100ms..1m")
	}
	p, err := openProcess(uint32(pid))
	if err != nil {
		return nil, err
	}
	m := &monitor{process: p, interval: interval, subs: make(map[chan graph.Event]*subscription)}
	if m.last, err = m.sample(); err != nil {
		syscall.CloseHandle(p.handle)
		return nil, err
	}
	m.revision = 1
	return m, nil
}

func (*monitor) ID() string               { return "sysmon" }
func (*monitor) Kind() graph.ProviderKind { return graph.VDP }

func (m *monitor) Query(ctx context.Context, s graph.Selector) ([]graph.Node, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.refresh(); err != nil {
		return nil, err
	}
	return graph.Filter(m.nodes(), s)
}

func (m *monitor) nodes() []graph.Node {
	rev := m.revision
	pid := strconv.AppendUint(nil, uint64(m.pid), 10)
	return []graph.Node{
		{ID: "process", Provider: m.ID(), Kind: m.Kind(), Role: "process", Name: m.name, Revision: rev,
			Attributes: graph.AttributeMap{"pid": pid},
			Cells: []graph.StateCell{
				{Name: "pid", Value: bytes.Clone(pid), Revision: rev},
				{Name: "workingSetBytes", Value: strconv.AppendUint(nil, uint64(m.last.workingSet), 10), Revision: rev},
				{Name: "foreground", Value: strconv.AppendBool(nil, m.last.focused), Revision: rev},
			}},
		{ID: "tcp", Parent: "process", Provider: m.ID(), Kind: m.Kind(), Role: "tcp", Name: "Established TCP", Revision: rev,
			Cells: []graph.StateCell{{Name: "connections", Value: strconv.AppendInt(nil, int64(m.last.connections), 10), Revision: rev}}},
	}
}

func (m *monitor) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	nodes, err := m.Query(ctx, graph.Selector{})
	if err != nil {
		return graph.StateCell{}, err
	}
	for _, n := range nodes {
		if n.ID == ref.Node {
			for _, cell := range n.Cells {
				if cell.Name == ref.Name {
					return cell, nil
				}
			}
		}
	}
	return graph.StateCell{}, errors.New("sysmon: unknown cell")
}

func (*monitor) Write(context.Context, graph.Write) (graph.Effect, error) {
	return graph.Effect{}, graph.ErrUnsupported
}
func (*monitor) Invoke(context.Context, graph.Action) (graph.Effect, error) {
	return graph.Effect{}, graph.ErrUnsupported
}
func (*monitor) Rollback(context.Context, string) error { return graph.ErrUnsupported }

func (m *monitor) refresh() error {
	if m.handle == 0 {
		return graph.ErrClosed
	}
	next, err := m.sample()
	if err != nil || next == m.last {
		return err
	}
	old := m.last
	m.last = next
	m.revision++
	if len(m.subs) == 0 {
		return nil
	}
	if next.workingSet != old.workingSet {
		m.emit("state.changed", "process", "workingSetBytes", strconv.AppendUint(nil, uint64(next.workingSet), 10))
	}
	if next.focused != old.focused {
		data := strconv.AppendBool(nil, next.focused)
		m.emit("state.changed", "process", "foreground", data)
		m.emit("bus.sysmon.focus", "process", "", data)
	}
	if next.connections != old.connections {
		data := strconv.AppendInt(nil, int64(next.connections), 10)
		m.emit("state.changed", "tcp", "connections", data)
		m.emit("bus.sysmon.connections", "tcp", "", data)
	}
	return nil
}

type subscription struct {
	nodes  []graph.NodeID
	cells  []graph.CellRef
	topics []string
	stop   func() bool
}

func (m *monitor) Subscribe(ctx context.Context, filter graph.Subscription) (<-chan graph.Event, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(m.subs) >= 64 {
		return nil, errors.New("sysmon: too many subscriptions")
	}
	if err := m.refresh(); err != nil {
		return nil, err
	}
	nodes, err := graph.Filter(m.nodes(), filter.Selector)
	if err != nil {
		return nil, err
	}
	s := &subscription{cells: slices.Clone(filter.Cells), topics: slices.Clone(filter.Topics)}
	for _, node := range nodes {
		s.nodes = append(s.nodes, node.ID)
	}
	ch := make(chan graph.Event, 16)
	m.subs[ch] = s
	m.workers.Add(1)
	s.stop = context.AfterFunc(ctx, func() {
		defer m.workers.Done()
		m.mu.Lock()
		defer m.mu.Unlock()
		m.drop(ch)
	})
	if m.stop != nil {
		return ch, nil
	}
	stop := make(chan struct{})
	m.stop = stop
	m.workers.Go(func() {
		tick := time.NewTicker(m.interval)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case <-tick.C:
				m.mu.Lock()
				if m.stop == stop && m.refresh() != nil {
					for out := range m.subs {
						m.drop(out)
					}
				}
				m.mu.Unlock()
			}
		}
	})
	return ch, nil
}

func (m *monitor) emit(topic string, node graph.NodeID, cell string, data []byte) {
	m.seq++
	for ch, s := range m.subs {
		if !slices.Contains(s.nodes, node) || len(s.cells) > 0 && !slices.Contains(s.cells, graph.CellRef{Node: node, Name: cell}) {
			continue
		}
		if len(s.topics) > 0 && !slices.ContainsFunc(s.topics, func(t string) bool {
			return t == topic || strings.HasSuffix(t, "*") && strings.HasPrefix(topic, t[:len(t)-1])
		}) {
			continue
		}
		select {
		case ch <- graph.Event{Sequence: m.seq, Topic: topic, Node: node, Cell: cell, Data: bytes.Clone(data)}:
		default:
			m.drop(ch)
		}
	}
}

func (m *monitor) drop(ch chan graph.Event) {
	if s := m.subs[ch]; s != nil {
		if s.stop() {
			m.workers.Done()
		}
		delete(m.subs, ch)
		close(ch)
		if len(m.subs) == 0 {
			close(m.stop)
			m.stop = nil
		}
	}
}

func (m *monitor) Close() error {
	m.mu.Lock()
	for ch := range m.subs {
		m.drop(ch)
	}
	var err error
	if m.handle != 0 {
		err = syscall.CloseHandle(m.handle)
		m.handle = 0
		m.table = nil
	}
	m.mu.Unlock()
	m.workers.Wait()
	return err
}
