package watch

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"voodoo/internal/runtime"
)

type lifecycle struct {
	mu                  sync.Mutex
	instance            string
	probeErr            error
	probes              []time.Time
	ops, events         []string
	failApply, failUndo string
}

func (l *lifecycle) setInstance(s string) { l.mu.Lock(); l.instance = s; l.mu.Unlock() }
func (l *lifecycle) setProbeErr(e error)  { l.mu.Lock(); l.probeErr = e; l.mu.Unlock() }
func (l *lifecycle) setFailUndo(s string) { l.mu.Lock(); l.failUndo = s; l.mu.Unlock() }
func (l *lifecycle) setFailApply(s string) { l.mu.Lock(); l.failApply = s; l.mu.Unlock() }

func (l *lifecycle) controls() ReattachSupervisor {
	return ReattachSupervisor{
		Probe: func(ctx context.Context, r WatchRule) (string, error) {
			l.mu.Lock()
			defer l.mu.Unlock()
			l.probes = append(l.probes, time.Now())
			return l.instance, l.probeErr
		},
		Apply: func(ctx context.Context, r WatchRule, m Mod) error {
			l.mu.Lock()
			l.ops = append(l.ops, "+"+m.ID)
			fail := m.ID == l.failApply
			l.mu.Unlock()
			if fail {
				return errors.New("install failed")
			}
			return ctx.Err()
		},
		Undo: func(ctx context.Context, r WatchRule, m Mod) error {
			l.mu.Lock()
			l.ops = append(l.ops, "-"+m.ID)
			fail := m.ID == l.failUndo
			l.mu.Unlock()
			if fail {
				return errors.New("undo failed")
			}
			return ctx.Err()
		},
		Notify: func(e WatchEvent) {
			l.mu.Lock()
			l.events = append(l.events, e.State.Status)
			l.mu.Unlock()
			if len(e.State.Rule.Mods) > 0 {
				e.State.Rule.Mods[0].ID = "event-copy"
			}
		},
	}
}

func (l *lifecycle) check(t *testing.T, w *Watch, status string, generation uint64, operations ...string) {
	t.Helper()
	synctest.Wait()
	got := w.State()
	l.mu.Lock()
	ops := slices.Clone(l.ops)
	l.ops = nil
	l.mu.Unlock()
	if got.Status != status || got.Generation != generation || !slices.Equal(ops, operations) {
		t.Fatalf("state %+v, operations %v; want %s gen %d, %v", got, ops, status, generation, operations)
	}
}

func rule() WatchRule {
	return WatchRule{Target: "demo:isolated", Port: 9876, Mods: []Mod{
		{ID: "c", Priority: 1}, {ID: "b", Priority: 1}, {ID: "z", Priority: -1},
	}}
}

func TestLifecycle(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := lifecycle{instance: "process-1"}
		input := rule()
		w, err := l.controls().Start(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		input.Mods[0].ID = "input-copy"
		l.check(t, w, "attached", 1, "+z", "+b", "+c")
		snapshot := w.State()
		snapshot.Rule.Mods[0].ID = "state-copy"
		synctest.Sleep(3 * poll)
		l.check(t, w, "attached", 1)
		l.mu.Lock()
		events := slices.Clone(l.events)
		l.mu.Unlock()
		if !slices.Equal(events, []string{"attaching", "attached"}) {
			t.Fatal("duplicate notifications", events)
		}
		l.setProbeErr(errors.New("not ready"))
		synctest.Sleep(poll)
		l.check(t, w, "attached", 1)
		if w.State().LastError != "not ready" || w.State().Instance != "process-1" {
			t.Fatal(w.State())
		}
		l.setProbeErr(nil)
		synctest.Sleep(minDelay)
		l.check(t, w, "attached", 1)
		if w.State().LastError != "" {
			t.Fatal(w.State())
		}

		l.setInstance("")
		synctest.Sleep(poll)
		l.check(t, w, "waiting", 1, "-c", "-b", "-z")
		if w.State().Instance != "" {
			t.Fatal(w.State())
		}
		l.setInstance("process-2")
		synctest.Sleep(minDelay)
		l.check(t, w, "attached", 2, "+z", "+b", "+c")
		l.setFailUndo("b")
		if err := w.Remove(t.Context(), "b"); err == nil || len(w.State().Rule.Mods) != 3 {
			t.Fatal(err, w.State())
		}
		l.check(t, w, "attached", 2, "-b")
		l.setFailUndo("")
		if err := w.Remove(t.Context(), "b"); err != nil {
			t.Fatal(err)
		}
		l.check(t, w, "attached", 2, "-b")
		if err := w.Remove(t.Context(), "b"); err == nil {
			t.Fatal("unknown mod")
		}
		l.setInstance("process-3")
		synctest.Sleep(poll)
		l.check(t, w, "attached", 3, "-c", "-z", "+z", "+c")
		if err := w.Stop(); err != nil {
			t.Fatal(err)
		}
		<-w.Done()
		l.check(t, w, "stopped", 3, "-c", "-z")
		if err := w.Remove(t.Context(), "c"); err == nil {
			t.Fatal("watch running after stop")
		}
		synctest.Sleep(time.Minute)
		l.check(t, w, "stopped", 3)
	})
}

func TestBackoffAndDormantRemoval(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var l lifecycle
		w, err := l.controls().Start(t.Context(), rule())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		synctest.Sleep(10 * time.Second)
		l.check(t, w, "waiting", 0)
		l.mu.Lock()
		probes := slices.Clone(l.probes)
		l.mu.Unlock()
		if len(probes) != 8 {
			t.Fatalf("unexpected probe count %d", len(probes))
		}
		for i, d := range []time.Duration{100, 200, 400, 800, 1600, 3000, 3000} {
			if got := probes[i+1].Sub(probes[i]); got != d*time.Millisecond {
				t.Fatalf("probe %d after %v", i+1, got)
			}
		}
		for _, id := range []string{"b", "c"} {
			if err := w.Remove(t.Context(), id); err != nil {
				t.Fatal(err)
			}
		}
		l.setInstance("restarted")
		synctest.Sleep(maxDelay)
		l.check(t, w, "attached", 1, "+z")
		if err := w.Remove(t.Context(), "z"); err != nil {
			t.Fatal(err)
		}
		<-w.Done()
		l.check(t, w, "stopped", 1, "-z")
		if len(w.State().Rule.Mods) != 0 {
			t.Fatal(w.State())
		}
	})
}

func TestRetryFailedRollbackBeforeReapplying(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := lifecycle{instance: "initial", failApply: "c", failUndo: "z"}
		w, err := l.controls().Start(t.Context(), rule())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		l.check(t, w, "rolling_back", 0, "+z", "+b", "+c", "-b", "-z")
		if got := w.State().LastError; !strings.Contains(got, "apply c") || !strings.Contains(got, "undo z") {
			t.Fatal(got)
		}
		synctest.Sleep(minDelay)
		l.check(t, w, "rolling_back", 0, "-z")
		l.setFailUndo("")
		synctest.Sleep(2 * minDelay)
		l.check(t, w, "waiting", 0, "-z", "+z", "+b", "+c", "-b", "-z")
		l.setFailApply("")
		synctest.Sleep(4 * minDelay)
		l.check(t, w, "attached", 1, "+z", "+b", "+c")

		l.setInstance("restarted")
		l.setFailUndo("b")
		synctest.Sleep(poll)
		l.check(t, w, "rolling_back", 1, "-c", "-b")
		if err := w.Remove(t.Context(), "c"); err != nil {
			t.Fatal(err)
		}
		l.setFailUndo("")
		synctest.Sleep(minDelay)
		l.check(t, w, "attached", 2, "-b", "-z", "+z", "+b")
		l.setFailUndo("z")
		if err := w.Stop(); err == nil || !strings.Contains(w.State().LastError, "undo z") {
			t.Fatal(err, w.State())
		}
		l.check(t, w, "stopped", 2, "-b", "-z", "-z", "-z")
	})
}

func TestLockRevocation(t *testing.T) {
	dir := t.TempDir()
	manifest := filepath.Join(dir, "mod.toml")
	write := func(contents string) {
		t.Helper()
		if err := os.WriteFile(manifest, []byte(contents), 0600); err != nil {
			t.Fatal(err)
		}
	}
	lock := func() {
		t.Helper()
		if err := runtime.WriteLock(dir); err != nil {
			t.Fatal(err)
		}
	}
	const approved = "[mod]\nid=\"c\"\n"
	write(approved)
	l := lifecycle{instance: "initial"}
	input := rule()
	input.Mods[0].Path = manifest
	input.Mods[0].Locked = true
	if _, err := l.controls().Start(t.Context(), input); err == nil {
		t.Fatal("accepted missing lock")
	}
	lock()
	synctest.Test(t, func(t *testing.T) {
		w, err := l.controls().Start(t.Context(), input)
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		l.check(t, w, "attached", 1, "+z", "+b", "+c")
		write(approved + "name=\"changed\"\n")
		l.setInstance("replacement")
		synctest.Sleep(poll)
		l.check(t, w, "waiting", 1, "-c", "-b", "-z")
		if !strings.Contains(w.State().LastError, "lock c") {
			t.Fatal(w.State())
		}
		lock()
		synctest.Sleep(minDelay)
		l.check(t, w, "waiting", 1)
		if !strings.Contains(w.State().LastError, "approved voodoo.lock changed") {
			t.Fatal(w.State())
		}
		write(approved)
		lock()
		synctest.Sleep(2 * minDelay)
		l.check(t, w, "attached", 2, "+z", "+b", "+c")
	})
}

func TestStopCancelsInFlightCall(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := lifecycle{instance: "ready"}
		s := l.controls()
		apply := s.Apply
		s.Apply = func(ctx context.Context, r WatchRule, m Mod) error {
			if m.ID == "b" {
				<-ctx.Done()
				return ctx.Err()
			}
			return apply(ctx, r, m)
		}
		w, err := s.Start(t.Context(), rule())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		l.check(t, w, "attaching", 0, "+z")
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := w.Remove(ctx, "z"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		for range 16 {
			wg.Go(func() {
				if err := w.Stop(); err != nil {
					t.Error(err)
				}
				if w.State().Status != "stopped" {
					t.Error(w.State())
				}
			})
		}
		wg.Wait()
		l.check(t, w, "stopped", 0, "-z")
	})
}

func TestParentCancelAndConcurrentRemove(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := lifecycle{instance: "ready"}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		w, err := l.controls().Start(ctx, rule())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		l.check(t, w, "attached", 1, "+z", "+b", "+c")
		results := make(chan error, 8)
		for range cap(results) {
			go func() {
				results <- w.Remove(ctx, "b")
			}()
		}
		success := 0
		for range cap(results) {
			if <-results == nil {
				success++
			}
		}
		if success != 1 {
			t.Fatal("unexpected successful removals", success)
		}
		l.check(t, w, "attached", 1, "-b")
		cancel()
		<-w.Done()
		l.check(t, w, "stopped", 1, "-c", "-z")
	})
}

func TestRejectInvalidRule(t *testing.T) {
	s := new(lifecycle).controls()
	for _, mutate := range []func(*WatchRule){
		func(r *WatchRule) { r.Target = ""; r.Port = 0 },
		func(r *WatchRule) { r.Port = 65536 },
		func(r *WatchRule) { r.PID = -1 },
		func(r *WatchRule) { r.Mods = nil },
		func(r *WatchRule) { r.Mods = make([]Mod, 65) },
		func(r *WatchRule) { r.Mods[0].ID = " " },
		func(r *WatchRule) { r.Mods[0].ID = "z" },
	} {
		r := rule()
		mutate(&r)
		if w, err := s.Start(t.Context(), r); err == nil {
			w.Stop()
			t.Fatal("accepted", r)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Start(ctx, rule()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.Probe = nil
	if _, err := s.Start(t.Context(), rule()); err == nil {
		t.Fatal("missing callback")
	}
}

func TestStopRetriesOnlyFailedReceipt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := lifecycle{instance: "ready", failUndo: "b"}
		s := l.controls()
		undo := s.Undo
		s.Undo = func(ctx context.Context, r WatchRule, m Mod) error {
			err := undo(ctx, r, m)
			if err != nil {
				l.setFailUndo("")
			}
			return err
		}
		w, err := s.Start(t.Context(), rule())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		l.check(t, w, "attached", 1, "+z", "+b", "+c")
		if err := w.Stop(); err != nil {
			t.Fatal(err)
		}
		l.check(t, w, "stopped", 1, "-c", "-b", "-b", "-z")
	})
}

func TestProbeDeadlineAndStopDuringUndo(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		l := lifecycle{instance: "ready"}
		s := l.controls()
		first := true
		s.Probe = func(ctx context.Context, _ WatchRule) (string, error) {
			if first {
				first = false
				<-ctx.Done()
				return "", ctx.Err()
			}
			l.mu.Lock()
			inst := l.instance
			l.mu.Unlock()
			return inst, nil
		}
		undo := s.Undo
		s.Undo = func(ctx context.Context, r WatchRule, m Mod) error {
			l.mu.Lock()
			empty := len(l.ops) == 0
			l.mu.Unlock()
			if m.ID == "b" && empty {
				<-ctx.Done()
				return ctx.Err()
			}
			return undo(ctx, r, m)
		}
		w, err := s.Start(t.Context(), rule())
		if err != nil {
			t.Fatal(err)
		}
		defer w.Stop()
		synctest.Sleep(2 * time.Second)
		if got := w.State().LastError; got != context.DeadlineExceeded.Error() {
			t.Fatal(got)
		}
		synctest.Sleep(minDelay)
		l.check(t, w, "attached", 1, "+z", "+b", "+c")
		removed := make(chan error, 1)
		go func() { removed <- w.Remove(t.Context(), "b") }()
		synctest.Wait()
		if err := w.Stop(); err != nil {
			t.Fatal(err)
		}
		if err := <-removed; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		l.check(t, w, "stopped", 1, "-c", "-b", "-z")
	})
}
