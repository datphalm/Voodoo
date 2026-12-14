package audio

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"math"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

type Config struct {
	PID        uint32
	AllowWrite bool
	Interval   time.Duration
	Threshold  float64
}

type session struct {
	id                     graph.NodeID
	pid                    uint32
	name                   string
	shared                 bool
	peak, volume           float32
	mute                   bool
	revision, peakRevision uint64
}

type mixer interface {
	sample() ([]session, error)
	set(graph.CellRef, uint32, uint32) error
	close()
}

type receipt struct {
	id     string
	PID    uint32        `json:"pid"`
	Ref    graph.CellRef `json:"cell"`
	Before uint32        `json:"before"`
	After  uint32        `json:"after"`
}

type subscription struct {
	graph.Subscription
	stop func() bool
}

type Provider struct {
	cfg        Config
	request    chan func()
	stop, done chan struct{}
	once       sync.Once
	err        error

	// COM, subscriptions and receipts are all owned by the same MTA thread.
	mix           mixer
	current, next map[graph.NodeID]session
	subs          map[chan graph.Event]subscription
	undo          []receipt
	revision, seq uint64
	wal           *journal.WALStore
}

func (*Provider) ID() string               { return "audio" }
func (*Provider) Kind() graph.ProviderKind { return graph.VDP }

func New(cfg Config) (*Provider, error) {
	return start(cfg, open)
}

func start(cfg Config, init func(uint32) (mixer, error)) (*Provider, error) {
	if cfg.AllowWrite && cfg.PID == 0 {
		return nil, errors.New("audio: --allow-write requires --pid")
	}
	if cfg.Interval == 0 {
		cfg.Interval = 100 * time.Millisecond
	}
	if cfg.Threshold == 0 {
		cfg.Threshold = .5
	}
	if cfg.Interval < 20*time.Millisecond || cfg.Interval > 10*time.Second || !(cfg.Threshold > 0 && cfg.Threshold <= 1) {
		return nil, errors.New("audio: interval must be 20ms..10s and threshold must be in (0,1]")
	}
	p := &Provider{cfg: cfg, request: make(chan func()), stop: make(chan struct{}), done: make(chan struct{}), subs: make(map[chan graph.Event]subscription)}
	if cfg.AllowWrite && os.Getenv("VOODOO_VDP_OWNED") == "1" {
		wal := journal.Default()
		p.wal = &wal
	}
	ready := make(chan error)
	go func() {
		defer close(p.done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		var err error
		p.mix, err = init(cfg.PID)
		ready <- err
		if err != nil {
			return
		}
		defer p.mix.close()
		ticker := time.NewTicker(cfg.Interval)
		defer ticker.Stop()
		for {
			select {
			case f := <-p.request:
				f()
			case <-ticker.C:
				if len(p.subs) != 0 && p.refresh() != nil {
					for ch := range p.subs {
						p.drop(ch)
					}
				}
			case <-p.stop:
				for ch := range p.subs {
					p.drop(ch)
				}
				// A failed restore must not cause an earlier write to the same
				// cell to overwrite a user's intervening change.
				for i := len(p.undo) - 1; i >= 0; i-- {
					p.err = errors.Join(p.err, p.restore(i))
				}
				return
			}
		}
	}()
	if err := <-ready; err != nil {
		<-p.done
		return nil, err
	}
	return p, nil
}

func (p *Provider) Close() error {
	p.once.Do(func() { close(p.stop) })
	<-p.done
	return p.err
}

func (p *Provider) call(ctx context.Context, fn func() error) error {
	result := make(chan error, 1)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-p.done:
		return graph.ErrClosed
	case p.request <- func() {
		if err := ctx.Err(); err != nil {
			result <- err
			return
		}
		result <- fn()
	}:
		// Mutations already in progress must deliver their receipt even if
		// the caller times out, so the VDP server can unwind on disconnect.
		return <-result
	}
}

func (p *Provider) refresh() error {
	samples, err := p.mix.sample()
	if err != nil {
		return err
	}
	if p.next == nil {
		p.next = make(map[graph.NodeID]session, len(samples))
	} else {
		clear(p.next)
	}
	for _, s := range samples {
		if p.cfg.PID != 0 && s.pid != p.cfg.PID {
			continue
		}
		old, exists := p.current[s.id]
		p.update(s, old, exists, p.next)
	}
	p.current, p.next = p.next, p.current
	return nil
}

func (p *Provider) update(s, old session, exists bool, into map[graph.NodeID]session) {
	s.revision, s.peakRevision = old.revision, old.peakRevision
	if !exists || s.volume != old.volume || s.mute != old.mute || s.shared != old.shared || s.name != old.name {
		p.revision++
		s.revision = p.revision
	}
	// A fluctuating peak must not invalidate a volume compare-and-swap.
	if !exists || s.peak != old.peak {
		p.revision++
		s.peakRevision = p.revision
	}
	into[s.id] = s
	if !exists || len(p.subs) == 0 {
		return
	}
	if old.volume != s.volume {
		p.publish(s, "audio.volume", "volume", s.volume)
	}
	if old.mute != s.mute {
		p.publish(s, "audio.mute", "mute", s.mute)
	}
	above := float64(s.peak) >= p.cfg.Threshold
	if above != (float64(old.peak) >= p.cfg.Threshold) {
		p.publish(s, "audio.threshold", "peak", map[string]any{"pid": s.pid, "peak": s.peak, "above": above, "threshold": p.cfg.Threshold})
	}
}

func raw(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

func (p *Provider) node(s session) graph.Node {
	write := p.cfg.AllowWrite && p.cfg.PID == s.pid && !s.shared
	pid := strconv.AppendUint(nil, uint64(s.pid), 10)
	return graph.Node{
		ID: s.id, Provider: p.ID(), Kind: p.Kind(), Role: "audio-session", Name: s.name, Revision: max(s.revision, s.peakRevision),
		Attributes: graph.AttributeMap{"pid": pid, "shared": raw(s.shared)},
		Cells: []graph.StateCell{
			{Name: "pid", Value: pid, Revision: s.revision},
			{Name: "name", Value: raw(s.name), Revision: s.revision},
			{Name: "peak", Value: raw(s.peak), Revision: s.peakRevision},
			{Name: "volume", Value: raw(s.volume), Writable: write, Revision: s.revision},
			{Name: "mute", Value: raw(s.mute), Writable: write, Revision: s.revision},
		},
	}
}

func (p *Provider) Query(ctx context.Context, q graph.Selector) ([]graph.Node, error) {
	var nodes []graph.Node
	err := p.call(ctx, func() error {
		if err := p.refresh(); err != nil {
			return err
		}
		nodes = make([]graph.Node, 0, len(p.current))
		for _, id := range slices.Sorted(maps.Keys(p.current)) {
			nodes = append(nodes, p.node(p.current[id]))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return graph.Filter(nodes, q)
}

func (p *Provider) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	var cell graph.StateCell
	err := p.call(ctx, func() error {
		if err := p.refresh(); err != nil {
			return err
		}
		if s, ok := p.current[ref.Node]; ok {
			for _, c := range p.node(s).Cells {
				if c.Name == ref.Name {
					cell = c
					return nil
				}
			}
		}
		return errors.New("audio: unknown session or cell")
	})
	return cell, err
}

func (*Provider) Invoke(context.Context, graph.Action) (graph.Effect, error) {
	return graph.Effect{}, graph.ErrUnsupported
}

func parseValue(name string, value json.RawMessage) (uint32, error) {
	switch name {
	case "mute":
		switch string(bytes.TrimSpace(value)) {
		case "true":
			return 1, nil
		case "false":
			return 0, nil
		}
	case "volume":
		var v *float64
		if json.Unmarshal(value, &v) == nil && v != nil && *v >= 0 && *v <= 1 {
			return math.Float32bits(float32(math.Abs(*v))), nil
		}
	}
	return 0, errors.New("audio: expected a volume in [0,1] or a boolean mute")
}

func (s session) bits(name string) uint32 {
	if name == "volume" {
		return math.Float32bits(s.volume)
	}
	if s.mute {
		return 1
	}
	return 0
}

var errConflict = errors.New("audio: session control changed externally")

func (p *Provider) change(ref graph.CellRef, before, after uint32) error {
	old, ok := p.current[ref.Node]
	if !ok || old.shared || old.pid != p.cfg.PID {
		return errors.New("audio: session outside write scope")
	}
	if old.bits(ref.Name) != before {
		return errConflict
	}
	if before == after {
		return nil
	}
	if err := p.mix.set(ref, before, after); err != nil {
		return err
	}
	s := old
	if ref.Name == "volume" {
		s.volume = math.Float32frombits(after)
	} else {
		s.mute = after != 0
	}
	p.update(s, old, true, p.current)
	return nil
}

func (p *Provider) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	var effect graph.Effect
	if !p.cfg.AllowWrite {
		return effect, errors.New("audio: read-only session")
	}
	to, err := parseValue(w.Cell.Name, w.Value)
	if err != nil {
		return effect, err
	}
	err = p.call(ctx, func() error {
		if len(p.undo) >= 4096 {
			return errors.New("audio: rollback journal full")
		}
		if err := p.refresh(); err != nil {
			return err
		}
		s, ok := p.current[w.Cell.Node]
		if !ok || s.shared || s.pid != p.cfg.PID {
			return errors.New("audio: session outside write scope")
		}
		if w.Expected != nil && *w.Expected != s.revision {
			return errConflict
		}
		before := s.bits(w.Cell.Name)
		for _, r := range slices.Backward(p.undo) {
			if r.Ref == w.Cell {
				if r.After != before {
					return errConflict
				}
				break
			}
		}
		r := receipt{rand.Text(), p.cfg.PID, w.Cell, before, to}
		if p.wal != nil && before != to {
			if err := p.wal.Claim(ctx, journal.ResourceClaim{ID: r.id, Kind: "audio", Receipt: raw(r)}); err != nil {
				return err
			}
		}
		if err := ctx.Err(); err != nil {
			return errors.Join(err, p.release(r))
		}
		if err := p.change(w.Cell, before, to); err != nil {
			return errors.Join(err, p.release(r))
		}
		effect = graph.Effect{UndoID: r.id, Value: bytes.Clone(w.Value)}
		p.undo = append(p.undo, r)
		return nil
	})
	return effect, err
}

func (p *Provider) release(r receipt) error {
	if p.wal == nil || r.Before == r.After {
		return nil
	}
	return p.wal.Release(context.Background(), r.id)
}

func (p *Provider) restore(index int) error {
	r := p.undo[index]
	for _, newer := range p.undo[index+1:] {
		if newer.Ref == r.Ref {
			return errors.New("audio: rollback newer writes to this control first")
		}
	}
	if r.Before != r.After {
		if err := p.change(r.Ref, r.After, r.Before); err != nil {
			return err
		}
	}
	p.undo = slices.Delete(p.undo, index, index+1)
	return p.release(r)
}

func (p *Provider) Rollback(ctx context.Context, id string) error {
	return p.call(ctx, func() error {
		i := slices.IndexFunc(p.undo, func(r receipt) bool { return r.id == id })
		if i < 0 {
			return errors.New("audio: unknown receipt")
		}
		return p.restore(i)
	})
}

func Recover(ctx context.Context, data json.RawMessage) error {
	return recoverWith(ctx, data, open)
}

func recoverWith(ctx context.Context, data json.RawMessage, init func(uint32) (mixer, error)) error {
	var r receipt
	valid := func(value uint32) bool {
		switch r.Ref.Name {
		case "mute":
			return value <= 1
		case "volume":
			v := math.Float32frombits(value)
			return v >= 0 && v <= 1
		}
		return false
	}
	if len(data) > 1024 || json.Unmarshal(data, &r) != nil || r.PID == 0 || len(r.Ref.Node) != 32 || !valid(r.Before) || !valid(r.After) {
		return errors.New("audio: invalid receipt")
	}
	if _, err := hex.DecodeString(string(r.Ref.Node)); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p, err := start(Config{PID: r.PID, AllowWrite: true}, init)
	if err != nil {
		return err
	}
	defer p.Close()
	// Recover holds the WAL writer lock. Restore directly, without generating
	// a second receipt, and tolerate a crash on either side of the setter.
	return p.call(ctx, func() error {
		if err := p.refresh(); err != nil {
			return err
		}
		s, ok := p.current[r.Ref.Node]
		if !ok || s.shared || s.pid != r.PID {
			return errors.New("audio: original session unavailable")
		}
		if s.bits(r.Ref.Name) == r.Before {
			return nil
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		return p.change(r.Ref, r.After, r.Before)
	})
}

func (p *Provider) Subscribe(ctx context.Context, filter graph.Subscription) (<-chan graph.Event, error) {
	if _, err := graph.Filter(nil, filter.Selector); err != nil {
		return nil, err
	}
	ch := make(chan graph.Event, 16)
	err := p.call(ctx, func() error {
		if len(p.subs) >= 64 {
			return errors.New("audio: too many subscriptions")
		}
		if err := p.refresh(); err != nil {
			return err
		}
		filter.Cells = slices.Clone(filter.Cells)
		filter.Topics = slices.Clone(filter.Topics)
		filter.Selector.Attributes = maps.Clone(filter.Selector.Attributes)
		for k, v := range filter.Selector.Attributes {
			filter.Selector.Attributes[k] = bytes.Clone(v)
		}
		stop := context.AfterFunc(ctx, func() {
			_ = p.call(context.Background(), func() error { p.drop(ch); return nil })
		})
		p.subs[ch] = subscription{filter, stop}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return ch, nil
}

func (p *Provider) drop(ch chan graph.Event) {
	if s, ok := p.subs[ch]; ok {
		s.stop()
		delete(p.subs, ch)
		close(ch)
	}
}

func (p *Provider) publish(s session, topic, cell string, data any) {
	p.seq++
	payload := raw(data)
	for ch, f := range p.subs {
		if len(f.Cells) > 0 && !slices.Contains(f.Cells, graph.CellRef{Node: s.id, Name: cell}) {
			continue
		}
		if len(f.Topics) > 0 && !slices.ContainsFunc(f.Topics, func(t string) bool {
			return t == topic || strings.HasSuffix(t, "*") && strings.HasPrefix(topic, t[:len(t)-1])
		}) {
			continue
		}
		if q := f.Selector; q.CSS != "" || q.Provider != "" || q.Kind != "" || len(q.Attributes) > 0 {
			matches, _ := graph.Filter([]graph.Node{p.node(s)}, q)
			if len(matches) == 0 {
				continue
			}
		}
		select {
		case ch <- graph.Event{Sequence: p.seq, Topic: topic, Cell: cell, Node: s.id, Data: bytes.Clone(payload)}:
		default:
			p.drop(ch)
		}
	}
}
