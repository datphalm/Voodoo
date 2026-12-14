package branch

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"voodoo/internal/diff"
)

// The capture callback sees all layers. Restore receives just owned, writable
// layers. Graph observations and delivered bus events can be marked ReadOnly.
type Hooks struct {
	Capture  func(context.Context) (diff.Snapshot, error)
	Restore  func(context.Context, diff.Snapshot) error
	ReadOnly []diff.Layer
}

type Info struct {
	Name       string   `json:"name"`
	Parent     string   `json:"parent,omitempty"`
	Current    bool     `json:"current"`
	Head       uint64   `json:"head"`
	Parents    []uint64 `json:"parents,omitempty"`
	MergedFrom string   `json:"mergedFrom,omitempty"`
	Changes    int      `json:"changes"`
	Bytes      int      `json:"bytes"`
}

type revision struct {
	id            uint64
	first, second *revision
	mergedFrom    string
	delta         []diff.Change
	bytes         int
}

type tip struct {
	parent     string
	fork, head *revision
}

type DAG struct {
	op      sync.Mutex
	mu      sync.RWMutex
	hooks   Hooks
	heads   map[string]tip
	current string
	seq     uint64
}

var (
	ErrVerification = errors.New("state restoration did not verify")
	ErrConflict     = errors.New("branch merge conflict")
	ErrLimit        = errors.New("session history limit reached")
)

func New(ctx context.Context, h Hooks) (*DAG, error) {
	if h.Capture == nil || h.Restore == nil {
		return nil, errors.New("capture and restore callbacks are required")
	}
	h.ReadOnly = slices.Clone(h.ReadOnly)
	d := &DAG{hooks: h, current: "main"}
	initial, err := d.hooks.capture(ctx)
	if err != nil {
		return nil, err
	}
	root := d.record(nil, nil, "", diff.Compare(nil, initial))
	d.heads = map[string]tip{"main": {fork: root, head: root}}
	return d, nil
}

func (h Hooks) capture(ctx context.Context) (diff.Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s, err := h.Capture(ctx)
	if err != nil {
		return nil, err
	}
	if err = s.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

func (d *DAG) record(first, second *revision, source string, delta []diff.Change) *revision {
	d.seq++
	r := &revision{id: d.seq, first: first, second: second, mergedFrom: source, delta: delta}
	for i := range delta {
		// Checkpoints borrow Before from the immutable first parent. Only
		// merges have a provider-owned Before that must be discarded.
		if second != nil {
			delta[i].Before = nil
		}
		delta[i].After = bytes.Clone(delta[i].After)
		r.bytes += len(delta[i].Layer) + len(delta[i].Key) + len(delta[i].After)
	}
	return r
}

// A merge delta is relative to the first parent. The second edge records
// provenance for future three-way merges and is never replayed twice.
func (r *revision) state() diff.Snapshot {
	var buf [16]*revision
	chain := buf[:0]
	for ; r != nil; r = r.first {
		chain = append(chain, r)
	}
	s := make(diff.Snapshot, 4)
	if len(chain) == 0 {
		return s
	}
	// The root is a sorted diff against an empty snapshot. Populate each
	// layer in one batch instead of looking it up again for every key.
	root := chain[len(chain)-1].delta
	for len(root) != 0 {
		layer, n := root[0].Layer, 1
		for n < len(root) && root[n].Layer == layer {
			n++
		}
		s.Reserve(layer, n)
		values := s[layer]
		for _, c := range root[:n] {
			values[c.Key] = c.After
		}
		root = root[n:]
	}
	for i := len(chain) - 2; i >= 0; i-- {
		for _, c := range chain[i].delta {
			s.Apply(c)
		}
	}
	return s
}

func (d *DAG) Current() string {
	d.mu.RLock()
	defer d.mu.RUnlock()
	return d.current
}

func (d *DAG) List() []Info {
	d.mu.RLock()
	defer d.mu.RUnlock()
	list := make([]Info, 0, len(d.heads))
	for name, t := range d.heads {
		r := t.head
		info := Info{Name: name, Parent: t.parent, Current: d.current == name, Head: r.id, MergedFrom: r.mergedFrom, Changes: len(r.delta), Bytes: r.bytes}
		if r.first != nil {
			info.Parents = []uint64{r.first.id}
		}
		if r.second != nil {
			info.Parents = append(info.Parents, r.second.id)
		}
		list = append(list, info)
	}
	slices.SortFunc(list, func(a, b Info) int {
		return cmp.Compare(d.heads[a.Name].fork.id, d.heads[b.Name].fork.id)
	})
	return list
}

func (d *DAG) Snapshot(name string) (diff.Snapshot, error) {
	d.mu.RLock()
	t, ok := d.heads[name]
	d.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("unknown branch %q", name)
	}
	return t.head.state().Clone(), nil
}

// Empty forks and merges preserve the state of their first parent.
func (r *revision) content() *revision {
	for r != nil && len(r.delta) == 0 {
		r = r.first
	}
	return r
}

func (d *DAG) Diff(a, b string) ([]diff.Change, error) {
	d.mu.RLock()
	left, lok := d.heads[a]
	right, rok := d.heads[b]
	d.mu.RUnlock()
	if !lok || !rok {
		return nil, fmt.Errorf("unknown branch in %q and %q", a, b)
	}
	l, r := left.head.content(), right.head.content()
	var changes []diff.Change
	switch {
	case l == r:
		return []diff.Change{}, nil
	case r != nil && r.second == nil && r.first.content() == l:
		changes = slices.Clone(r.delta)
	case l != nil && l.second == nil && l.first.content() == r:
		changes = slices.Clone(l.delta)
		for i := range changes {
			changes[i].Before, changes[i].After = changes[i].After, changes[i].Before
		}
	default:
		changes = diff.Compare(l.state(), r.state())
	}
	for i := range changes {
		changes[i].Before = bytes.Clone(changes[i].Before)
		changes[i].After = bytes.Clone(changes[i].After)
	}
	return changes, nil
}

func (h Hooks) writable(s diff.Snapshot) diff.Snapshot {
	if len(h.ReadOnly) == 0 {
		return s
	}
	out := diff.Snapshot{}
	for layer, values := range s {
		if !slices.Contains(h.ReadOnly, layer) {
			out[layer] = values
		}
	}
	return out
}

func (h Hooks) apply(ctx context.Context, to diff.Snapshot) error {
	if err := h.Restore(ctx, to.Clone()); err != nil {
		return err
	}
	got, err := h.capture(ctx)
	if err != nil {
		return err
	}
	if changes := diff.Compare(to, h.writable(got)); len(changes) > 0 {
		return fmt.Errorf("%w: %s %q (%d differences)", ErrVerification, changes[0].Layer, changes[0].Key, len(changes))
	}
	return nil
}

// A saved revision already owns the pre-restore values. Only reconstruct it
// if compensation is needed. Unsaved provider state must be copied up front.
func (h Hooks) restore(ctx context.Context, before, to diff.Snapshot, saved *revision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	before, to = h.writable(before), h.writable(to)
	if len(diff.Compare(before, to)) == 0 {
		return nil
	}
	if saved == nil {
		before = before.Clone()
	}
	err := h.apply(ctx, to)
	if err == nil {
		return nil
	}
	if saved != nil {
		before = h.writable(saved.state())
	}
	// A timed-out write may already have happened. Compensation must outlive
	// that request and complete before publishing or releasing the writer.
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if undoErr := h.apply(cleanup, before); undoErr != nil {
		return errors.Join(err, fmt.Errorf("rollback failed: %w", undoErr))
	}
	return err
}

func ancestors(roots ...*revision) map[*revision]bool {
	seen := make(map[*revision]bool)
	for len(roots) > 0 {
		r := roots[len(roots)-1]
		roots = roots[:len(roots)-1]
		if r != nil && !seen[r] {
			seen[r] = true
			roots = append(roots, r.first, r.second)
		}
	}
	return seen
}

func (d *DAG) reserve(r *revision) error {
	if r == d.heads[d.current].head {
		return nil
	}
	roots := make([]*revision, 1, len(d.heads)+1)
	roots[0] = r
	for _, t := range d.heads {
		roots = append(roots, t.head)
	}
	all := ancestors(roots...)
	total := 0
	for r := range all {
		total += r.bytes + 80*len(r.delta)
	}
	if total > 64<<20 || len(all) > 4096 {
		return ErrLimit
	}
	return nil
}

func (d *DAG) save(live diff.Snapshot) tip {
	t := d.heads[d.current]
	if changes := diff.Compare(t.head.state(), live); len(changes) > 0 {
		t.head = d.record(t.head, nil, "", changes)
	}
	return t
}

// op serializes live mutations while mu protects only published branch tips.
// Capture and Restore can inspect the DAG without deadlocking their caller.
func (d *DAG) Checkpoint(ctx context.Context) error {
	d.op.Lock()
	defer d.op.Unlock()
	live, err := d.hooks.capture(ctx)
	if err != nil {
		return err
	}
	t := d.save(live)
	if err := d.reserve(t.head); err != nil {
		return err
	}
	d.mu.Lock()
	d.heads[d.current] = t
	d.mu.Unlock()
	return nil
}

func (d *DAG) Fork(ctx context.Context, name string) error {
	d.op.Lock()
	defer d.op.Unlock()
	if name == "" || len(name) > 64 || name == "." || name == ".." || strings.ContainsFunc(name, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '.' || r == '-')
	}) {
		return errors.New("invalid branch name")
	}
	if _, ok := d.heads[name]; ok {
		return fmt.Errorf("branch %q already exists", name)
	}
	if len(d.heads) >= 128 {
		return ErrLimit
	}
	live, err := d.hooks.capture(ctx)
	if err != nil {
		return err
	}
	t := d.save(live)
	fork := d.record(t.head, nil, "", nil)
	if err := d.reserve(fork); err != nil {
		return err
	}
	d.mu.Lock()
	d.heads[d.current] = t
	d.heads[name] = tip{parent: d.current, fork: fork, head: fork}
	d.current = name
	d.mu.Unlock()
	return nil
}

func (d *DAG) Checkout(ctx context.Context, name string) error {
	d.op.Lock()
	defer d.op.Unlock()
	dst, ok := d.heads[name]
	if !ok {
		return fmt.Errorf("unknown branch %q", name)
	}
	if name == d.current {
		return ctx.Err()
	}
	live, err := d.hooks.capture(ctx)
	if err != nil {
		return err
	}
	t := d.save(live)
	if err := d.reserve(t.head); err != nil {
		return err
	}
	if err := d.hooks.restore(ctx, live, dst.head.state(), t.head); err != nil {
		return err
	}
	d.mu.Lock()
	d.heads[d.current] = t
	d.current = name
	d.mu.Unlock()
	return nil
}

// Rewind discards a dirty working state first, then steps back one checkpoint.
// A branch never rewinds beyond its fork, even after its parent moves.
func (d *DAG) Rewind(ctx context.Context) error {
	d.op.Lock()
	defer d.op.Unlock()
	live, err := d.hooks.capture(ctx)
	if err != nil {
		return err
	}
	t := d.heads[d.current]
	target := t.head.state()
	if t.head != t.fork && len(diff.Compare(d.hooks.writable(live), d.hooks.writable(target))) == 0 {
		t.head = t.head.first
		target = t.head.state()
	}
	if err := d.hooks.restore(ctx, live, target, nil); err != nil {
		return err
	}
	d.mu.Lock()
	d.heads[d.current] = t
	d.mu.Unlock()
	return nil
}

func (d *DAG) Reset(ctx context.Context) error {
	return d.ResetWith(ctx, d.hooks)
}

// ResetWith lets a closing session restore only the layers it owns. Other
// providers may already be offline and unwind their own journals on close.
func (d *DAG) ResetWith(ctx context.Context, h Hooks) error {
	if h.Capture == nil || h.Restore == nil {
		return errors.New("capture and restore callbacks are required")
	}
	d.op.Lock()
	defer d.op.Unlock()
	root := d.heads["main"].fork
	live, err := h.capture(ctx)
	if err != nil {
		return err
	}
	if err := h.restore(ctx, live, root.state(), nil); err != nil {
		return err
	}
	d.mu.Lock()
	d.heads = map[string]tip{"main": {fork: root, head: root}}
	d.current = "main"
	d.mu.Unlock()
	return nil
}

func mergeBase(a, b *revision) (*revision, error) {
	left, right := ancestors(a), ancestors(b)
	var best *revision
	for r := range left {
		if right[r] && (best == nil || r.id > best.id) {
			best = r
		}
	}
	path := ancestors(best)
	for r := range left {
		if right[r] && !path[r] {
			return nil, fmt.Errorf("%w: multiple merge bases", ErrConflict)
		}
	}
	return best, nil
}

func (d *DAG) Merge(ctx context.Context, source string) error {
	d.op.Lock()
	defer d.op.Unlock()
	src, ok := d.heads[source]
	if !ok {
		return fmt.Errorf("unknown branch %q", source)
	}
	if source == d.current {
		return errors.New("cannot merge a branch into itself")
	}
	live, err := d.hooks.capture(ctx)
	if err != nil {
		return err
	}
	ours := d.save(live)
	before := ours.head
	base, err := mergeBase(ours.head, src.head)
	if err != nil {
		return err
	}
	merged := live
	if base != src.head {
		merged = live.Clone()
		for _, c := range diff.Compare(d.hooks.writable(base.state()), d.hooks.writable(src.head.state())) {
			current := live[c.Layer][c.Key]
			if !bytes.Equal(current, c.Before) && !bytes.Equal(current, c.After) {
				return fmt.Errorf("%w: %s %q", ErrConflict, c.Layer, c.Key)
			}
			merged.Apply(c)
		}
		if err := merged.Validate(); err != nil {
			return err
		}
		ours.head = d.record(ours.head, src.head, source, diff.Compare(live, merged))
	}
	if err := d.reserve(ours.head); err != nil {
		return err
	}
	if err := d.hooks.restore(ctx, live, merged, before); err != nil {
		return err
	}
	d.mu.Lock()
	d.heads[d.current] = ours
	d.mu.Unlock()
	return nil
}
