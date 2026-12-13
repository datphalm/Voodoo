package graph

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strings"
	"sync"
)

var (
	ErrUnsupported = errors.ErrUnsupported
	ErrClosed      = errors.New("graph: registry closed")
	ErrProvider    = errors.New("graph: unknown provider")
)

type source struct {
	p        GraphProvider
	ctx      context.Context
	cancel   context.CancelFunc
	active   sync.WaitGroup
	change   sync.Mutex
	owner    string
	receipts []string
}

type Registry struct {
	mu                        sync.Mutex
	sources                   map[string]*source
	subs                      map[*subscriber]struct{}
	snapshot                  map[NodeID]Node
	revision, sequence, epoch uint64
	outbound                  chan Event
	done                      chan struct{}
	workers                   sync.WaitGroup
	close                     sync.Once
	err                       error
}

var _ GraphProvider = (*Registry)(nil)

func (*Registry) ID() string         { return "registry" }
func (*Registry) Kind() ProviderKind { return "registry" }

func NewRegistry(publish func(Event)) *Registry {
	r := &Registry{sources: make(map[string]*source), subs: make(map[*subscriber]struct{}), snapshot: make(map[NodeID]Node), done: make(chan struct{})}
	if publish != nil {
		r.outbound = make(chan Event, 32)
		r.workers.Go(func() {
			for {
				select {
				case <-r.done:
					return
				case e := <-r.outbound:
					publish(e)
				}
			}
		})
	}
	return r
}

func ValidProviderID(id string) bool {
	if id == "" || len(id) > 128 || id == "." || id == ".." {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

// A successful registration transfers provider ownership to the registry.
func (r *Registry) Register(p GraphProvider) error {
	if p == nil || p == r || !ValidProviderID(p.ID()) || p.Kind() == "" {
		return errors.New("graph: invalid provider")
	}
	id := p.ID()
	r.mu.Lock()
	open, exists := r.sources != nil, r.sources[id] != nil
	r.mu.Unlock()
	if !open {
		return ErrClosed
	}
	if exists {
		return fmt.Errorf("graph: duplicate provider %q", id)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stream, err := p.Subscribe(ctx, Subscription{})
	if err != nil && !errors.Is(err, ErrUnsupported) {
		cancel()
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sources == nil {
		cancel()
		return ErrClosed
	}
	if _, ok := r.sources[id]; ok {
		cancel()
		return fmt.Errorf("graph: duplicate provider %q", id)
	}
	src := &source{p: p, ctx: ctx, cancel: cancel}
	r.sources[id] = src
	r.epoch++
	if stream != nil {
		src.active.Go(func() {
			for {
				select {
				case <-ctx.Done():
					return
				case e, ok := <-stream:
					if !ok {
						return
					}
					r.receive(src, e)
				}
			}
		})
	}
	return nil
}

func (r *Registry) Providers() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Sorted(maps.Keys(r.sources))
}

func (s *source) close() error {
	s.cancel()
	s.active.Wait()
	return s.p.Close()
}

func (r *Registry) Unregister(id string) error {
	r.mu.Lock()
	src := r.sources[id]
	if src == nil {
		r.mu.Unlock()
		return ErrProvider
	}
	r.workers.Add(1)
	defer r.workers.Done()
	delete(r.sources, id)
	r.epoch++
	var diff GraphDiff
	for key, n := range r.snapshot {
		if n.Provider == id {
			diff.Removed = append(diff.Removed, key)
			delete(r.snapshot, key)
		}
	}
	if len(diff.Removed) != 0 {
		slices.Sort(diff.Removed)
		r.changedLocked(&diff)
	}
	r.mu.Unlock()
	return src.close()
}

func (r *Registry) Close() error {
	r.close.Do(func() {
		r.mu.Lock()
		sources := r.sources
		r.sources = nil
		r.snapshot = nil
		close(r.done)
		for s := range r.subs {
			r.dropLocked(s)
		}
		r.mu.Unlock()
		for _, src := range sources {
			src.cancel()
		}
		for _, id := range slices.Sorted(maps.Keys(sources)) {
			r.err = errors.Join(r.err, sources[id].close())
		}
		r.workers.Wait()
	})
	return r.err
}

// Provider IDs cannot contain '/', so native identifiers can be kept verbatim.
func (r *Registry) acquire(ctx context.Context, id string) (*source, context.Context, func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, nil, err
	}
	r.mu.Lock()
	src := r.sources[id]
	if src == nil {
		closed := r.sources == nil
		r.mu.Unlock()
		if closed {
			return nil, nil, nil, ErrClosed
		}
		return nil, nil, nil, ErrProvider
	}
	src.active.Add(1)
	r.mu.Unlock()
	op, cancel := context.WithCancel(ctx)
	stop := context.AfterFunc(src.ctx, cancel)
	return src, op, func() { stop(); cancel(); src.active.Done() }, nil
}

func scope(id string, n NodeID) NodeID {
	if n == "" {
		return ""
	}
	return NodeID(id + "/" + string(n))
}

func cloneNode(n Node) Node {
	n.Attributes = maps.Clone(n.Attributes)
	for k, v := range n.Attributes {
		n.Attributes[k] = bytes.Clone(v)
	}
	n.Actions = slices.Clone(n.Actions)
	for i := range n.Actions {
		n.Actions[i].Schema = bytes.Clone(n.Actions[i].Schema)
	}
	n.Cells = slices.Clone(n.Cells)
	for i := range n.Cells {
		n.Cells[i].Value = bytes.Clone(n.Cells[i].Value)
	}
	return n
}

func scoped(p GraphProvider, n Node) Node {
	n = cloneNode(n)
	n.ID, n.Parent = scope(p.ID(), n.ID), scope(p.ID(), n.Parent)
	n.Provider, n.Kind = p.ID(), p.Kind()
	return n
}

func (r *Registry) Query(ctx context.Context, s Selector) ([]Node, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	groups, err := parseSelector(s.CSS)
	if err != nil {
		return nil, err
	}
	r.mu.Lock()
	if r.sources == nil {
		r.mu.Unlock()
		return nil, ErrClosed
	}
	ids := make([]string, 0, len(r.sources))
	for id, src := range r.sources {
		if (s.Provider == "" || id == s.Provider) && (s.Kind == "" || s.Kind == src.p.Kind()) {
			ids = append(ids, id)
		}
	}
	r.mu.Unlock()
	slices.Sort(ids)
	nodes := make([]Node, 0)
	seen := make(map[NodeID]struct{})
	for _, id := range ids {
		src, c, release, err := r.acquire(ctx, id)
		if err != nil {
			return nil, err
		}
		batch, err := src.p.Query(c, Selector{})
		if err != nil {
			release()
			return nil, fmt.Errorf("graph: %s: %w", id, err)
		}
		for _, n := range batch {
			v := scoped(src.p, n)
			if _, exists := seen[v.ID]; exists || v.ID == "" {
				release()
				return nil, fmt.Errorf("graph: invalid or duplicate node ID %q", v.ID)
			}
			seen[v.ID] = struct{}{}
			nodes = append(nodes, v)
		}
		release()
	}
	return filter(nodes, s, groups), nil
}

func (r *Registry) Read(ctx context.Context, ref CellRef) (StateCell, error) {
	id, node, _ := strings.Cut(string(ref.Node), "/")
	if node == "" {
		return StateCell{}, ErrProvider
	}
	src, c, release, err := r.acquire(ctx, id)
	if err != nil {
		return StateCell{}, err
	}
	defer release()
	ref.Node = NodeID(node)
	cell, err := src.p.Read(c, ref)
	cell.Value = bytes.Clone(cell.Value)
	return cell, err
}

func (r *Registry) Write(ctx context.Context, w Write) (Effect, error) {
	return r.mutate(ctx, w.Cell.Node, func(p GraphProvider, c context.Context, n NodeID) (Effect, error) {
		w.Cell.Node = n
		return p.Write(c, w)
	})
}

func (r *Registry) Invoke(ctx context.Context, a Action) (Effect, error) {
	return r.mutate(ctx, a.Node, func(p GraphProvider, c context.Context, n NodeID) (Effect, error) {
		a.Node = n
		return p.Invoke(c, a)
	})
}

type ownerKey struct{}

// WithOwner groups reversible effects that may be removed independently of
// the session. VDP v1 receipts can depend on all earlier writes on the driver.
func WithOwner(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, ownerKey{}, owner)
}

func (r *Registry) mutate(ctx context.Context, node NodeID, fn func(GraphProvider, context.Context, NodeID) (Effect, error)) (Effect, error) {
	id, local, _ := strings.Cut(string(node), "/")
	if local == "" {
		return Effect{}, ErrProvider
	}
	src, c, release, err := r.acquire(ctx, id)
	if err != nil {
		return Effect{}, err
	}
	defer release()
	var owner string
	if src.p.Kind() == VDP {
		src.change.Lock()
		defer src.change.Unlock()
		owner, _ = ctx.Value(ownerKey{}).(string)
		if src.owner != "" && src.owner != owner {
			return Effect{}, fmt.Errorf("graph: driver has uncommitted writes from %s", src.owner)
		}
	}
	effect, err := fn(src.p, c, NodeID(local))
	if owner != "" && effect.UndoID != "" {
		src.owner = owner
		src.receipts = append(src.receipts, effect.UndoID)
	}
	if effect.UndoID != "" {
		effect.UndoID = id + "/" + effect.UndoID
	}
	effect.Value = bytes.Clone(effect.Value)
	return effect, err
}

func (r *Registry) Rollback(ctx context.Context, undoID string) error {
	id, receipt, _ := strings.Cut(undoID, "/")
	if receipt == "" {
		return ErrProvider
	}
	src, c, release, err := r.acquire(ctx, id)
	if err != nil {
		return err
	}
	defer release()
	if src.p.Kind() != VDP {
		return src.p.Rollback(c, receipt)
	}
	src.change.Lock()
	defer src.change.Unlock()
	n := len(src.receipts)
	if n > 0 && src.receipts[n-1] != receipt {
		return errors.New("graph: driver mutations must roll back in reverse order")
	}
	if err := src.p.Rollback(c, receipt); err != nil {
		return err
	}
	if n > 0 {
		src.receipts[n-1] = ""
		src.receipts = src.receipts[:n-1]
		if n == 1 {
			src.owner = ""
		}
	}
	return nil
}

// Refresh never overwrites a newer provider diff that arrived during a query.
func (r *Registry) Refresh(ctx context.Context) (GraphDiff, error) {
	r.mu.Lock()
	epoch := r.epoch
	r.mu.Unlock()
	nodes, err := r.Query(ctx, Selector{})
	if err != nil {
		return GraphDiff{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sources == nil {
		return GraphDiff{}, ErrClosed
	}
	if epoch != r.epoch {
		return GraphDiff{}, errors.New("graph: snapshot changed during refresh")
	}
	diff := GraphDiff{From: r.revision, To: r.revision}
	next := make(map[NodeID]Node, len(nodes))
	for _, n := range nodes {
		next[n.ID] = n
		if prev, exists := r.snapshot[n.ID]; !exists {
			diff.Added = append(diff.Added, cloneNode(n))
		} else if !reflect.DeepEqual(prev, n) {
			diff.Updated = append(diff.Updated, cloneNode(n))
		}
	}
	for id := range r.snapshot {
		if _, ok := next[id]; !ok {
			diff.Removed = append(diff.Removed, id)
		}
	}
	if len(diff.Added)+len(diff.Updated)+len(diff.Removed) > 0 {
		slices.Sort(diff.Removed)
		r.snapshot = next
		r.changedLocked(&diff)
	}
	return diff, nil
}
