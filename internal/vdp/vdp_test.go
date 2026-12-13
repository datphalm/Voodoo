//go:build windows

package vdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"voodoo/internal/graph"
)

func TestExternalDriver(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "driver.exe")
	if b, err := exec.CommandContext(t.Context(), "go", "build", "-o", exe, "./testdata/driver").CombinedOutput(); err != nil {
		t.Fatalf("build driver: %v: %s", err, b)
	}
	for _, name := range []string{"pipe", "stdio", "bad-auth", "abrupt-disconnect"} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			var c *Client
			var err error
			if name == "stdio" {
				c, err = Start(ctx, exe)
			} else {
				h, err := NewSession()
				if err != nil {
					t.Fatal(err)
				}
				pipe := PipePrefix + h.Session
				child := exec.CommandContext(ctx, exe, "--pipe", pipe)
				child.Env = append(child.Environ(), envSession+"="+h.Session, envToken+"="+h.Token)
				var stderr bytes.Buffer
				child.Stderr = &stderr
				if err = child.Start(); err != nil {
					t.Fatal(err)
				}
				done := make(chan error, 1)
				go func() { done <- child.Wait() }()
				defer func() {
					select {
					case err := <-done:
						if name == "bad-auth" {
							if err == nil || !strings.Contains(stderr.String(), "unauthorized") || strings.Contains(stderr.String(), h.Token) {
								t.Errorf("unclean auth failure: %v %q", err, stderr.String())
							}
						} else if err != nil {
							t.Errorf("driver exit: %v %s", err, stderr.String())
						}
					case <-time.After(3 * time.Second):
						cancel()
						<-done
						t.Error("driver failed to exit")
					}
					path, _ := pipePath(pipe)
					handle, openErr := syscall.CreateFile(path, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_OVERLAPPED, 0)
					if openErr == nil {
						syscall.CloseHandle(handle)
					}
					if !errors.Is(openErr, syscall.ERROR_FILE_NOT_FOUND) {
						t.Errorf("pipe still exists: %v", openErr)
					}
				}()
				if name == "bad-auth" {
					h.Token = strings.Repeat("x", 64)
				}
				c, err = DialPipe(ctx, pipe, h)
				if name == "bad-auth" {
					var rpc *RPCError
					if c != nil || !errors.As(err, &rpc) || rpc.Code != -32001 {
						t.Fatalf("unexpected auth result: %v %v", c, err)
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			w := c.Welcome()
			if w.Version != 1 || len(w.Capabilities) != 6 || w.Driver != "test-driver" {
				t.Fatal(w)
			}
			const node = "workspace/counter"
			if name == "abrupt-disconnect" {
				if _, err := c.Invoke(ctx, Invoke{Node: node, Name: "increment"}); err != nil {
					t.Fatal(err)
				}
				c.conn.close()
				<-c.Done()
				return
			}
			bus := make(chan graph.Event, 16)
			r := graph.NewRegistry(func(e graph.Event) { bus <- e })
			defer r.Close()
			if err := r.Register(c); err != nil {
				t.Fatal(err)
			}
			ns, err := r.Query(ctx, graph.Selector{CSS: "counter[unit=items][provider=test-driver]", Kind: graph.VDP})
			if err != nil || len(ns) != 1 || ns[0].ID != "test-driver/"+node {
				t.Fatalf("query: %+v %v", ns, err)
			}
			ref := graph.CellRef{Node: ns[0].ID, Name: "count"}
			subCtx, stop := context.WithCancel(ctx)
			stream, err := r.Subscribe(subCtx, graph.Subscription{Cells: []graph.CellRef{ref}})
			if err != nil {
				stop()
				t.Fatal(err)
			}
			defer stop()
			// Force an overlapped write larger than both 64 KiB pipe buffers.
			args, _ := json.Marshal(strings.Repeat("x", 192<<10))
			effect, err := r.Invoke(ctx, graph.Action{Node: ref.Node, Name: "increment", Args: args})
			if err != nil || string(effect.Value) != "1" || effect.UndoID != "test-driver/receipt/1" {
				t.Fatalf("invoke: %+v %v", effect, err)
			}
			for _, ch := range []<-chan graph.Event{stream, bus} {
				select {
				case event := <-ch:
					if event.Cell != "count" || event.Node != ref.Node || event.Topic != "state.changed" || string(event.Data) != "1" {
						t.Fatal(event)
					}
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			stop()
			select {
			case _, ok := <-stream:
				if ok {
					t.Fatal("subscription still open")
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			cell, err := r.Read(ctx, ref)
			if err != nil || string(cell.Value) != "1" {
				t.Fatal(cell, err)
			}
			expected := uint64(0)
			if _, err := r.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage("4"), Expected: &expected}); err == nil {
				t.Fatal("accepted stale write")
			}
			if err := r.Rollback(ctx, effect.UndoID); err != nil {
				t.Fatal(err)
			}
			if err := r.Rollback(ctx, effect.UndoID); err == nil {
				t.Fatal("double rollback")
			}
			cell, err = r.Read(ctx, ref)
			if err != nil || string(cell.Value) != "0" {
				t.Fatal(cell, err)
			}
			var wg sync.WaitGroup
			for range 16 {
				wg.Go(func() {
					if got, err := r.Read(ctx, ref); err != nil || string(got.Value) != "0" {
						t.Errorf("concurrent read: %+v %v", got, err)
					}
				})
			}
			wg.Wait()
			for _, v := range []string{"40", "42"} {
				if _, err := r.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage(v)}); err != nil {
					t.Fatal(err)
				}
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			select {
			case <-c.Done():
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestPipeCancellation(t *testing.T) {
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := pipePath(PipePrefix + "unsafe/remote"); err == nil {
		t.Fatal("accepted a path")
	}
	if _, err := pipePath("\\\\remote\\pipe\\voodoo-vdp-abc"); err == nil {
		t.Fatal("accepted remote pipe")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	r := graph.NewRegistry(nil)
	if err := ServePipe(ctx, PipePrefix+h.Session, h, r, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if _, err := r.Query(t.Context(), graph.Selector{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal("registry not closed", err)
	}
}
func TestPipeReopenAndConcurrentClose(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	name := PipePrefix + h.Session
	for i := range 12 {
		result := make(chan error, 1)
		go func() { result <- ServePipe(ctx, name, h, graph.NewRegistry(nil), nil) }()
		c, err := DialPipe(ctx, name, h)
		if err != nil {
			t.Fatalf("cycle %d: %v", i, err)
		}
		subCtx, stop := context.WithCancel(ctx)
		ch, err := c.Subscribe(subCtx, graph.Subscription{})
		if err != nil {
			stop()
			c.Close()
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		wg.Go(stop)
		for range 3 {
			wg.Go(func() {
				if err := c.Close(); err != nil {
					t.Errorf("close %d: %v", i, err)
				}
			})
		}
		wg.Wait()
		select {
		case err := <-result:
			if err != nil {
				t.Fatalf("server %d: %v", i, err)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("unexpected event")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
}
