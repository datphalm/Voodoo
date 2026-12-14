package branch

import (
	"context"
	"fmt"
	"sync"
	"testing"

	"voodoo/internal/diff"
)

func TestStressForkDiffCheckout(t *testing.T) {
	ctx := t.Context()
	// Live state is intentionally unsynchronized. Writers must serialize
	// provider callbacks, while readers can retain their own snapshot bytes.
	live := diff.Snapshot{}
	must(t, live.Set(diff.Globals, "score", 0))
	d, err := New(ctx, Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) { return live, nil },
		Restore: func(_ context.Context, s diff.Snapshot) error { live = s; return nil },
	})
	must(t, err)
	must(t, d.Fork(ctx, "blue"))
	must(t, live.Set(diff.Globals, "score", 1))
	must(t, d.Checkpoint(ctx))

	const workers = 24
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			<-start
			name := fmt.Sprintf("fork-%d", i)
			if err := d.Fork(ctx, name); err != nil {
				t.Error(err)
				return
			}
			for range 8 {
				for _, dest := range []string{"main", "blue", name} {
					if err := d.Checkout(ctx, dest); err != nil {
						t.Error(err)
						return
					}
					changes, err := d.Diff("main", "blue")
					if err != nil || len(changes) != 1 || string(changes[0].Before) != "0" || string(changes[0].After) != "1" {
						t.Errorf("unstable diff: %v (%v)", changes, err)
						return
					}
					changes[0].After[0] = '9'
				}
			}
		})
	}
	close(start)
	wg.Wait()
	if len(d.List()) != workers+2 {
		t.Fatal("lost fork")
	}
	must(t, d.Checkout(ctx, "blue"))
	if string(live[diff.Globals]["score"]) != "1" {
		t.Fatal("diff mutation leaked into checkout")
	}
	must(t, d.Reset(ctx))
	if string(live[diff.Globals]["score"]) != "0" || d.Current() != "main" || len(d.List()) != 1 {
		t.Fatal("reset did not restore root")
	}
}
