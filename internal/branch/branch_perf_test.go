package branch

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"

	"voodoo/internal/diff"
)

func TestDiffMatchesSnapshots(t *testing.T) {
	ctx := t.Context()
	live := diff.Snapshot{}
	d, err := New(ctx, Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) { return live, nil },
		Restore: func(_ context.Context, s diff.Snapshot) error { live = s; return nil },
	})
	must(t, err)
	check := func(a, b string) {
		t.Helper()
		left, err := d.Snapshot(a)
		must(t, err)
		right, err := d.Snapshot(b)
		must(t, err)
		want := diff.Compare(left, right)
		for range 2 {
			got, err := d.Diff(a, b)
			must(t, err)
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("%s -> %s got %+v want %+v", a, b, got, want)
			}
			// None of the returned storage can alias the revision history.
			for i := range got {
				clear(got[i].Before)
				clear(got[i].After)
				got[i] = diff.Change{}
			}
		}
	}
	must(t, d.Fork(ctx, "empty"))
	must(t, d.Fork(ctx, "base"))
	check("empty", "base")
	must(t, live.Set(diff.Globals, "n", 1))
	must(t, live.Set(diff.LocalStorage, "remove", nil))
	must(t, d.Checkpoint(ctx))
	check("empty", "base")
	check("base", "empty")
	must(t, d.Fork(ctx, "other"))
	must(t, d.Fork(ctx, "child"))
	live[diff.Globals]["n"][0] = '2'
	delete(live, diff.LocalStorage)
	must(t, live.Set(diff.Bus, "add", nil))
	must(t, d.Checkpoint(ctx))
	check("child", "base")
	check("other", "child")
	check("main", "child")
	must(t, d.Checkout(ctx, "base"))
	must(t, d.Merge(ctx, "child"))
	check("base", "other")
	check("base", "child")
	check("main", "base")
}

func TestAdjacentDiffAllocations(t *testing.T) {
	ctx := t.Context()
	s := diff.Snapshot{diff.Globals: {"n": json.RawMessage("1")}}
	d, err := New(ctx, Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) { return s, nil },
		Restore: func(context.Context, diff.Snapshot) error { return nil },
	})
	must(t, err)
	must(t, d.Fork(ctx, "edit"))
	s[diff.Globals]["n"][0] = '2'
	must(t, d.Checkpoint(ctx))
	if n := testing.AllocsPerRun(50, func() {
		changes, err := d.Diff("main", "edit")
		if err != nil || len(changes) != 1 || string(changes[0].Before) != "1" || string(changes[0].After) != "2" {
			t.Fatal(changes, err)
		}
	}); n > 4 {
		t.Fatalf("adjacent diff allocated %.0f times for a single change", n)
	}
}

func TestCheckoutRestoresDirtyWritableValues(t *testing.T) {
	ctx := t.Context()
	live := diff.Snapshot{diff.Globals: {"n": json.RawMessage("1")}, diff.Bus: {"event": json.RawMessage("0")}}
	calls := 0
	failed := errors.New("provider failed")
	d, err := New(ctx, Hooks{
		ReadOnly: []diff.Layer{diff.Bus},
		Capture:  func(context.Context) (diff.Snapshot, error) { return live, nil },
		Restore: func(_ context.Context, s diff.Snapshot) error {
			calls++
			if _, ok := s[diff.Bus]; ok {
				t.Fatal("read-only data reached restore")
			}
			if calls == 1 {
				live[diff.Globals]["n"][0] = '9'
				return failed
			}
			live[diff.Globals] = s[diff.Globals]
			return nil
		},
	})
	must(t, err)
	must(t, d.Fork(ctx, "edit"))
	live[diff.Globals]["n"][0] = '3'
	if err := d.Checkout(ctx, "main"); !errors.Is(err, failed) || calls != 2 || d.Current() != "edit" || string(live[diff.Globals]["n"]) != "3" {
		t.Fatalf("compensation lost dirty state (%v, %d calls, %v)", err, calls, live)
	}
}
