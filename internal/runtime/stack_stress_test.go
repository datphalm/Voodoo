package runtime_test

import (
	"context"
	"fmt"
	"sync"
	"testing"

	rt "voodoo/internal/runtime"
)

func TestStressInstallTransformUndo(t *testing.T) {
	ctx := t.Context()
	s := stack(t, rt.Host{})
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 16 {
		m := manifest(t, fmt.Sprintf("mod-%02d", i), i, "")
		wg.Go(func() {
			<-start
			for range 16 {
				// Each installation has a distinct lifetime. A transform
				// retaining an old snapshot must never run after its undo.
				active := false
				h := rt.Hook{
					Target: "title",
					Install: func(context.Context) (rt.Undo, error) {
						active = true
						return func(context.Context) error {
							if !active {
								t.Error("duplicate undo")
							}
							active = false
							return nil
						}, nil
					},
					Transform: func(_ context.Context, b []byte) ([]byte, error) {
						if !active {
							t.Error("stale transform")
						}
						return append(b, byte(i)), nil
					},
				}
				if err := s.Install(ctx, m, h); err != nil {
					t.Error(err)
					return
				}
				out, err := s.Transform(ctx, "title", nil)
				if err != nil {
					t.Error(err)
					return
				}
				own := false
				for j, id := range out {
					if j > 0 && out[j-1] >= id {
						t.Errorf("duplicate or unordered hooks: %v", out)
					}
					own = own || id == byte(i)
				}
				if !own {
					t.Error("lost installed hook")
				}
				if err := s.UndoMod(m.Mod.ID); err != nil || active {
					t.Errorf("undo %s: %v, active=%t", m.Mod.ID, err, active)
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
	if s.Len() != 0 {
		t.Fatalf("leaked mods: %v", s.Mods())
	}
}
