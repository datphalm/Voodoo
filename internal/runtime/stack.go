package runtime

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/sandbox"
)

type Undo func(context.Context) error

type Host struct {
	Graph   graph.GraphProvider
	Publish func(context.Context, string, json.RawMessage) error
	Driver  func(context.Context, DriverSpec) (graph.GraphProvider, error)
	Actions map[string]Handler
	Allow   func(modID, capability string) error
	OnError func(error)
}

type RunAction func(context.Context, string, Rule, graph.Event) (Undo, error)

type Handler struct {
	Requires []string
	Run      RunAction
	// Bind captures a scope before concurrent event dispatch begins.
	Bind func(context.Context, string, Rule) (RunAction, Undo, error)
}

type Hook struct {
	Target     string
	Capability string
	Exclusive  bool
	Transform  func(context.Context, []byte) ([]byte, error)
	Install    func(context.Context) (Undo, error)
}

type Stack struct {
	host   Host
	ctx    context.Context
	stop   func() bool
	ops    sync.Mutex
	closed bool
	mu     sync.RWMutex
	mods   []*installed
	owners map[string]string
}

type installed struct {
	meta     ModMeta
	gate     sandbox.Gate
	hooks    []Hook
	fetch    []intercept
	rules    []reaction
	drivers  map[string]graph.GraphProvider
	ctx      context.Context
	cancel   context.CancelFunc
	workers  sync.WaitGroup
	draining atomic.Bool
	run      sync.Mutex
	guard    context.Context // guarded by run
	journal  []Undo
}

func New(ctx context.Context, host Host) *Stack {
	s := &Stack{ctx: ctx, host: host, owners: make(map[string]string)}
	s.ops.Lock()
	s.stop = context.AfterFunc(ctx, func() { s.report(s.Close()) })
	s.ops.Unlock()
	return s
}

func (s *Stack) report(err error) {
	if err != nil && s.host.OnError != nil {
		s.host.OnError(err)
	}
}

// Writers replace the slice. Readers may keep a snapshot across host callbacks.
func (s *Stack) snapshot() []*installed {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mods
}

func (s *Stack) Mods() []ModMeta {
	mods := s.snapshot()
	out := make([]ModMeta, 0, len(mods))
	for _, m := range mods {
		out = append(out, copyMeta(m.meta))
	}
	return out
}

func (s *Stack) Len() int { return len(s.snapshot()) }

func copyMeta(m ModMeta) ModMeta {
	m.Targets = slices.Clone(m.Targets)
	m.Capabilities = slices.Clone(m.Capabilities)
	return m
}

func (s *Stack) find(id string) *installed {
	for _, m := range s.snapshot() {
		if m.meta.ID == id {
			return m
		}
	}
	return nil
}

// HasMod includes a draining mod until all its inverses have succeeded.
func (s *Stack) HasMod(id string) bool { return s.find(id) != nil }

func (s *Stack) Draining(id string) bool {
	m := s.find(id)
	return m != nil && m.draining.Load()
}

// Preflight validates a replacement before the current package loses any
// effects. Install checks again while holding the writer lock.
func (s *Stack) Preflight(manifest Manifest, hooks ...Hook) error {
	_, err := s.prepare(manifest, hooks, true)
	return err
}

func (s *Stack) prepare(manifest Manifest, hooks []Hook, replace bool) (*installed, error) {
	m, err := compileMod(manifest, &s.host)
	if err != nil {
		return nil, err
	}
	m.hooks = slices.Clone(hooks)
	if err := s.checkConflicts(m, replace); err != nil {
		return nil, err
	}
	if s.host.Allow != nil {
		for _, cap := range m.meta.Capabilities {
			if err := s.host.Allow(m.meta.ID, cap); err != nil {
				return nil, err
			}
		}
	}
	return m, nil
}

func (s *Stack) Install(ctx context.Context, manifest Manifest, hooks ...Hook) error {
	s.ops.Lock()
	defer s.ops.Unlock()
	if s.closed || s.ctx.Err() != nil {
		return context.Canceled
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	m, err := s.prepare(manifest, hooks, false)
	if err != nil {
		return err
	}
	m.ctx, m.cancel = context.WithCancel(s.ctx)
	setup, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(m.ctx, cancel)
	defer stop()
	if err = s.start(setup, m, manifest.Drivers); err != nil {
		if undoErr := m.drain(); undoErr != nil {
			s.add(m)
			return errors.Join(err, undoErr)
		}
		return err
	}
	s.add(m)
	m.startTimers(s)
	return nil
}

func CompareMods(a, b ModMeta) int {
	return cmp.Or(cmp.Compare(a.Priority, b.Priority), strings.Compare(a.ID, b.ID))
}

func (s *Stack) add(m *installed) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i, _ := slices.BinarySearchFunc(s.mods, m.meta, func(other *installed, key ModMeta) int {
		return CompareMods(other.meta, key)
	})
	s.mods = slices.Insert(slices.Clip(s.mods), i, m)
}

func (s *Stack) checkConflicts(m *installed, replace bool) error {
	targets := make(map[string]bool)
	for _, h := range m.hooks {
		cap := h.Capability
		if cap == "" {
			cap = "dom"
		}
		if err := m.gate.Require(cap); err != nil {
			return err
		}
		if h.Target == "" || h.Install == nil && h.Transform == nil {
			return errors.New("invalid hook")
		}
		if exclusive, ok := targets[h.Target]; ok && (exclusive || h.Exclusive) {
			return fmt.Errorf("hook conflict on %q", h.Target)
		}
		targets[h.Target] = h.Exclusive
	}
	for _, other := range s.snapshot() {
		if m.meta.ID == other.meta.ID {
			if replace {
				continue
			}
			return fmt.Errorf("mod %q already installed", m.meta.ID)
		}
		for _, h := range other.hooks {
			if exclusive, ok := targets[h.Target]; ok && (exclusive || h.Exclusive) {
				return fmt.Errorf("hook %q conflicts with %q", h.Target, other.meta.ID)
			}
		}
		for _, a := range m.fetch {
			if a.Stage != "Request" {
				continue
			}
			for _, b := range other.fetch {
				if b.Stage == "Request" && a.URL == b.URL && sameType(a.ResourceType, b.ResourceType) {
					return fmt.Errorf("request mock conflicts with %q", other.meta.ID)
				}
			}
		}
	}
	return nil
}

func (s *Stack) start(ctx context.Context, m *installed, drivers []DriverSpec) error {
	for _, d := range drivers {
		// Providers must stay alive for rollback even after the event stream stops.
		life, cancel := context.WithCancel(context.WithoutCancel(m.ctx))
		stop := context.AfterFunc(ctx, cancel)
		p, err := s.host.Driver(life, d)
		stop()
		if p == nil {
			cancel()
			if err == nil {
				err = errors.New("driver returned no provider")
			}
			return err
		}
		m.drivers[d.Name] = p
		m.journal = append(m.journal, func(context.Context) error {
			cancel()
			return p.Close()
		})
		if err != nil {
			return err
		}
		if p.Kind() != graph.VDP {
			return errors.New("driver must implement VDP v1")
		}
	}
	for _, h := range m.hooks {
		if h.Install == nil {
			continue
		}
		undo, err := h.Install(ctx)
		if undo != nil {
			m.journal = append(m.journal, undo)
		}
		if err != nil {
			return err
		}
		if undo == nil {
			return errors.New("installed hook missing undo")
		}
	}
	for i := range m.rules {
		r := &m.rules[i]
		if r.custom.Bind == nil {
			continue
		}
		run, undo, err := r.custom.Bind(ctx, m.meta.ID, r.Rule)
		if undo != nil {
			m.journal = append(m.journal, undo)
		}
		if err != nil {
			return err
		}
		if run == nil {
			return errors.New("empty bound action")
		}
		r.custom.Run = run
	}
	if err := s.fire(ctx, m, graph.Event{Topic: "apply"}); err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, m.cancel)
	defer stop()
	if err := s.subscribe(m); err != nil {
		return err
	}
	return ctx.Err()
}

func (s *Stack) UndoMod(id string) error {
	s.ops.Lock()
	defer s.ops.Unlock()
	if m := s.find(id); m != nil {
		return s.remove(m)
	}
	return fmt.Errorf("mod %q not installed", id)
}

func (s *Stack) remove(m *installed) error {
	if err := m.drain(); err != nil {
		return err
	}
	s.mu.Lock()
	s.mods = slices.DeleteFunc(slices.Clone(s.mods), func(cur *installed) bool { return cur == m })
	s.mu.Unlock()
	return nil
}

// Pop only successful entries. Failed rollbacks are retryable, with the
// provider and all earlier dependencies intact but new effects disabled.
func (m *installed) drain() error {
	m.draining.Store(true)
	m.cancel()
	m.workers.Wait()
	m.run.Lock()
	defer m.run.Unlock()
	if len(m.journal) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for len(m.journal) > 0 {
		i := len(m.journal) - 1
		if err := m.journal[i](ctx); err != nil {
			return fmt.Errorf("undo %s: %w", m.meta.ID, err)
		}
		m.journal[i] = nil
		m.journal = m.journal[:i]
	}
	return nil
}

func (s *Stack) Close() error {
	s.ops.Lock()
	defer s.ops.Unlock()
	s.closed = true
	s.stop()
	var errs []error
	for _, m := range slices.Backward(s.snapshot()) {
		if err := s.remove(m); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
