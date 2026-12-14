package watch

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"voodoo/internal/runtime"
)

const (
	poll     = 500 * time.Millisecond
	minDelay = 100 * time.Millisecond
	maxDelay = 3 * time.Second
)

type Watch struct {
	state  atomic.Pointer[WatchState]
	remove chan removal
	cancel context.CancelFunc
	done   chan struct{}
	err    error
}

type removal struct {
	ctx   context.Context
	id    string
	reply chan error
}

// The worker owns all mutations. Active effects always form a prefix of Mods,
// even after a partial apply or failed rollback.
type worker struct {
	*Watch
	ReattachSupervisor
	WatchState
	active int
	locks  map[string][sha256.Size]byte
}

// Start snapshots a rule. Callbacks run serially, must honor cancellation and
// treat their rule as immutable. Apply owns any cleanup on a failed install.
// Notify may read State but must not block on Remove or Stop.
func (s ReattachSupervisor) Start(ctx context.Context, rule WatchRule) (*Watch, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if s.Probe == nil || s.Apply == nil || s.Undo == nil {
		return nil, errors.New("watch requires probe, apply and undo")
	}
	if rule.PID < 0 || rule.Port < 0 || rule.Port > 65535 ||
		rule.PID == 0 && rule.Port == 0 && strings.TrimSpace(rule.Target) == "" {
		return nil, errors.New("invalid watch target, PID or port")
	}
	if len(rule.Mods) == 0 || len(rule.Mods) > 64 {
		return nil, errors.New("watch requires 1..64 mods")
	}
	rule.Mods = slices.Clone(rule.Mods)
	slices.SortFunc(rule.Mods, func(a, b Mod) int {
		return runtime.CompareMods(runtime.ModMeta{ID: a.ID, Priority: a.Priority}, runtime.ModMeta{ID: b.ID, Priority: b.Priority})
	})
	seen := make(map[string]bool, len(rule.Mods))
	r := &worker{
		Watch:              &Watch{remove: make(chan removal), done: make(chan struct{})},
		ReattachSupervisor: s,
		WatchState:         WatchState{Rule: rule, Status: "waiting"},
	}
	for _, m := range rule.Mods {
		if m.ID == "" || len(m.ID) > 64 || strings.TrimSpace(m.ID) != m.ID || seen[m.ID] {
			return nil, fmt.Errorf("invalid or duplicate watch mod %q", m.ID)
		}
		seen[m.ID] = true
	}
	if err := r.verifyLocks(ctx); err != nil {
		return nil, err
	}
	initial := r.WatchState
	r.state.Store(&initial)
	ctx, r.cancel = context.WithCancel(ctx)
	go r.run(ctx)
	return r.Watch, nil
}

func (r *worker) verifyLocks(ctx context.Context) error {
	for _, m := range r.Rule.Mods {
		if !m.Locked {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		sum, err := verify(m.Path)
		if err != nil {
			return fmt.Errorf("lock %s: %w", m.ID, err)
		}
		if r.locks == nil {
			r.locks = make(map[string][sha256.Size]byte)
		}
		if pin, ok := r.locks[m.ID]; !ok {
			r.locks[m.ID] = sum
		} else if pin != sum {
			return fmt.Errorf("lock %s: approved voodoo.lock changed", m.ID)
		}
	}
	return ctx.Err()
}

func verify(path string) ([sha256.Size]byte, error) {
	if strings.EqualFold(filepath.Base(path), "mod.toml") {
		path = filepath.Dir(path)
	}
	if err := runtime.VerifyLock(path); err != nil {
		return [sha256.Size]byte{}, err
	}
	// VerifyLock checks the live tree. Also pin the approved lock itself,
	// otherwise replacing both the package and its lock authorizes new code.
	f, err := os.OpenInRoot(path, "voodoo.lock")
	if err != nil {
		return [sha256.Size]byte{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, (1<<20)+1))
	if len(data) > 1<<20 {
		return [sha256.Size]byte{}, errors.New("oversized voodoo.lock")
	}
	return sha256.Sum256(data), err
}

func (w *Watch) State() WatchState {
	s := *w.state.Load()
	s.Rule.Mods = slices.Clone(s.Rule.Mods)
	return s
}

func (w *Watch) Done() <-chan struct{} { return w.done }

func (w *Watch) Stop() error {
	w.cancel()
	<-w.done
	return w.err
}

func (w *Watch) Remove(ctx context.Context, id string) error {
	req := removal{ctx, id, make(chan error, 1)}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-w.done:
		return errors.New("watch stopped")
	case w.remove <- req:
	}
	select {
	case err := <-req.reply:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (r *worker) publish(status string, err error) {
	r.Status, r.LastError = status, ""
	if err != nil {
		r.LastError = err.Error()
	}
	old := r.state.Load()
	if old.Status == r.Status && old.Instance == r.Instance && old.Generation == r.Generation &&
		old.LastError == r.LastError && len(old.Rule.Mods) == len(r.Rule.Mods) {
		return
	}
	next := r.WatchState
	r.state.Store(&next)
	if r.Notify != nil {
		r.Notify(WatchEvent{At: time.Now().UTC(), State: r.State()})
	}
}

func (r *worker) run(ctx context.Context) {
	defer close(r.done)
	defer r.cancel()
	timer := time.NewTimer(0)
	defer timer.Stop()
	delay := minDelay
	for len(r.Rule.Mods) > 0 && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case req := <-r.remove:
			req.reply <- r.drop(ctx, req)
		case <-timer.C:
			r.tick(ctx)
			if r.Status == "attached" && r.LastError == "" {
				timer.Reset(poll)
				delay = minDelay
			} else {
				timer.Reset(delay)
				delay = min(2*delay, maxDelay)
			}
		}
	}
	r.err = r.drain(2)
	r.publish("stopped", r.err)
}

func (r *worker) drop(lifetime context.Context, req removal) error {
	if err := req.ctx.Err(); err != nil {
		return err
	}
	i := slices.IndexFunc(r.Rule.Mods, func(m Mod) bool { return m.ID == req.id })
	if i < 0 {
		return fmt.Errorf("mod %q is not watched", req.id)
	}
	if i < r.active {
		ctx, cancel := context.WithTimeout(req.ctx, 10*time.Second)
		stop := context.AfterFunc(lifetime, cancel)
		err := r.Undo(ctx, r.Rule, r.Rule.Mods[i])
		stop()
		cancel()
		if err != nil {
			r.publish(r.Status, err)
			return err
		}
		r.active--
	}
	// Published snapshots may still be read concurrently.
	r.Rule.Mods = slices.Delete(slices.Clone(r.Rule.Mods), i, i+1)
	delete(r.locks, req.id)
	if len(r.Rule.Mods) == 0 {
		r.Instance = ""
		r.publish("stopped", nil)
	} else {
		r.publish(r.Status, nil)
	}
	return nil
}

func (r *worker) drain(retries int) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for r.active > 0 {
		m := r.Rule.Mods[r.active-1]
		err := r.Undo(ctx, r.Rule, m)
		if err == nil {
			r.active--
			continue
		}
		if retries > 0 {
			retries--
			select {
			case <-ctx.Done():
			case <-time.After(minDelay):
				continue
			}
		}
		return fmt.Errorf("undo %s: %w", m.ID, err)
	}
	r.Instance = ""
	return nil
}

func (r *worker) rollback(cause error) bool {
	if err := r.drain(0); err != nil {
		r.publish("rolling_back", errors.Join(cause, err))
		return false
	}
	r.publish("waiting", cause)
	return true
}

func (r *worker) tick(ctx context.Context) {
	if r.Status == "rolling_back" && !r.rollback(nil) || ctx.Err() != nil {
		return
	}
	probe, cancel := context.WithTimeout(ctx, 2*time.Second)
	id, err := r.Probe(probe, r.Rule)
	cancel()
	if err != nil || id == r.Instance {
		// A timed-out probe is not evidence that a live stack disappeared.
		r.publish(r.Status, err)
		return
	}
	if r.active != 0 && !r.rollback(nil) {
		return
	}
	if id == "" {
		return
	}
	if err := r.verifyLocks(ctx); err != nil {
		r.publish("waiting", err)
		return
	}
	r.Instance = id
	r.publish("attaching", nil)
	setup, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	for _, m := range r.Rule.Mods {
		err := setup.Err()
		if err == nil {
			err = r.Apply(setup, r.Rule, m)
		}
		if err != nil {
			r.rollback(fmt.Errorf("apply %s: %w", m.ID, err))
			return
		}
		r.active++
	}
	r.Generation++
	r.publish("attached", nil)
}
