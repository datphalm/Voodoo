package runtime_test

import (
	"context"
	"errors"
	"testing"
	"time"

	rt "voodoo/internal/runtime"
)

func TestTransformContextLifetime(t *testing.T) {
	type key struct{}
	type custom struct {
		context.Context
		extra any
	}
	parent := context.WithValue(t.Context(), key{}, "stack")
	for _, root := range []context.Context{parent, custom{parent, []int{1}}} {
		s := rt.New(root, rt.Host{})
		var last context.Context
		hook := rt.Hook{Target: "data", Transform: func(ctx context.Context, data []byte) ([]byte, error) {
			if ctx.Err() != nil {
				t.Fatal("received an expired context")
			}
			if _, err := s.Transform(ctx, "data", data); err == nil {
				t.Fatal("recursive transform accepted")
			}
			last = ctx
			return data, nil
		}}
		if err := s.Install(root, manifest(t, "context", 0, ""), hook); err != nil {
			t.Fatal(err)
		}
		child := context.WithValue(root, key{}, "caller")
		for _, ctx := range []context.Context{root, child, root} {
			if _, err := s.Transform(ctx, "data", nil); err != nil {
				t.Fatal(err)
			}
			if last.Value(key{}) != ctx.Value(key{}) || !errors.Is(last.Err(), context.Canceled) {
				t.Fatal("hook lost caller values or outlived the call")
			}
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTransformCancellation(t *testing.T) {
	for _, source := range []string{"caller", "undo", "undo-with-caller"} {
		t.Run(source, func(t *testing.T) {
			root := t.Context()
			s := stack(t, rt.Host{})
			caller, cancel := context.WithCancel(root)
			defer cancel()
			if source == "undo" {
				caller = root
			}
			entered := make(chan struct{})
			hook := rt.Hook{Target: "data", Transform: func(ctx context.Context, data []byte) ([]byte, error) {
				close(entered)
				select {
				case <-ctx.Done():
					return data, ctx.Err()
				case <-time.After(5 * time.Second):
					return nil, errors.New("hook was not canceled")
				}
			}}
			if err := s.Install(root, manifest(t, "cancel", 0, ""), hook); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				_, err := s.Transform(caller, "data", nil)
				result <- err
			}()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("hook was not called")
			}
			if source == "caller" {
				cancel()
			} else if err := s.UndoMod("cancel"); err != nil {
				t.Fatal(err)
			}
			if err := <-result; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
		})
	}
}

func TestTransformPanicReleasesCall(t *testing.T) {
	s := rt.New(t.Context(), rt.Host{})
	var call context.Context
	h := rt.Hook{Target: "data", Transform: func(ctx context.Context, _ []byte) ([]byte, error) {
		call = ctx
		panic("hook failure")
	}}
	if err := s.Install(t.Context(), manifest(t, "panic", 0, ""), h); err != nil {
		t.Fatal(err)
	}
	func() {
		defer func() {
			if recover() != "hook failure" {
				t.Fatal("hook panic was swallowed")
			}
		}()
		s.Transform(t.Context(), "data", nil)
	}()
	if !errors.Is(call.Err(), context.Canceled) {
		t.Fatal("hook context survived panic")
	}
	done := make(chan error, 1)
	go func() { done <- s.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("hook panic blocked shutdown")
	}
}
