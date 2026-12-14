package uia

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graph"
)

func TestDesktopRoot(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for range 3 {
		p, err := New(ctx, Options{})
		if err != nil {
			t.Fatal(err)
		}
		nodes, err := p.Query(ctx, graph.Selector{})
		p.Close()
		if err != nil || len(nodes) != 1 || nodes[0].ID == "" || nodes[0].Kind != graph.UIA || len(nodes[0].Cells) < 2 {
			t.Fatalf("desktop query: %v, %+v", err, nodes)
		}
		if _, err := p.Query(ctx, graph.Selector{}); !errors.Is(err, context.Canceled) {
			t.Fatalf("closed: %v", err)
		}
		if err := p.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

// The UIA client must never block the window thread that handles WM_GETOBJECT.
func ownedWindow(t *testing.T, setup ...func(uintptr)) uintptr {
	t.Helper()
	created := make(chan uintptr, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		typeName := "Static"
		if len(setup) > 0 {
			typeName = "#32770"
		}
		class, _ := syscall.UTF16PtrFromString(typeName)
		name, _ := syscall.UTF16PtrFromString("Voodoo UIA π")
		hwnd, _, _ := user.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(class)), uintptr(unsafe.Pointer(name)), 0x00cf0000, 0, 0, 320, 320, 0, 0, 0, 0)
		if hwnd != 0 {
			for _, fn := range setup {
				fn(hwnd)
				user.NewProc("SetWindowPos").Call(hwnd, 0, 0xffff8000, 0xffff8000, 0, 0, 0x55)
			}
		}
		created <- hwnd
		if hwnd == 0 {
			return
		}
		defer user.NewProc("DestroyWindow").Call(hwnd)
		msg := struct {
			hwnd    uintptr
			id      uint32
			w, l    uintptr
			time    uint32
			x, y    int32
			private uint32
		}{}
		get := user.NewProc("GetMessageW")
		dispatch := user.NewProc("DispatchMessageW")
		for {
			n, _, _ := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(n) <= 0 || msg.id == 0x8001 {
				return
			}
			dispatch.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()
	hwnd := <-created
	if hwnd == 0 {
		t.Fatal("could not create local HWND")
	}
	t.Cleanup(func() {
		user.NewProc("PostMessageW").Call(hwnd, 0x8001, 0, 0)
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			t.Error("window did not exit")
		}
	})
	return hwnd
}

func TestOwnWindow(t *testing.T) {
	hwnd := ownedWindow(t)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	p, err := New(ctx, Options{HWND: hwnd, PID: uint32(os.Getpid()), Depth: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	nodes, err := p.Query(ctx, graph.Selector{})
	if err != nil || len(nodes) == 0 {
		t.Fatalf("window: %v, %+v", err, nodes)
	}
	root := nodes[0]
	if root.Name != "Voodoo UIA π" || root.Parent != "" || root.Provider != "uia" || root.Attributes["hwnd"] == nil {
		t.Fatalf("invalid root: %+v", root)
	}
	t.Logf("owned window %s (%s), %d nodes", root.ID, root.Role, len(nodes))
	cell, err := p.Read(ctx, graph.CellRef{Node: root.ID, Name: "name"})
	if err != nil || string(cell.Value) != "\"Voodoo UIA π\"" || cell.Writable {
		t.Fatalf("read: %+v %v", cell, err)
	}
	result, err := p.Invoke(ctx, graph.Action{Node: root.ID, Name: "inspect"})
	if err != nil || !json.Valid(result.Value) {
		t.Fatalf("invoke: %s %v", result.Value, err)
	}
	if _, err := p.Write(ctx, graph.Write{}); !errors.Is(err, ErrReadOnly) {
		t.Fatal("accepted write")
	}
	subCtx, stop := context.WithCancel(ctx)
	defer stop()
	events, err := p.Subscribe(subCtx, graph.Subscription{Cells: []graph.CellRef{{Node: root.ID, Name: "name"}}})
	if err != nil {
		t.Fatal(err)
	}
	name, _ := syscall.UTF16PtrFromString("Changed")
	if ok, _, _ := user.NewProc("SetWindowTextW").Call(hwnd, uintptr(unsafe.Pointer(name))); ok == 0 {
		t.Fatal("rename failed")
	}
	select {
	case e := <-events:
		if e.Topic != "graph.changed" || e.Diff == nil || len(e.Diff.Updated) != 1 || e.Diff.Updated[0].Name != "Changed" || e.Diff.Updated[0].Revision <= cell.Revision {
			t.Fatalf("change: %+v", e.Diff)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	stop()
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("subscription still open")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("subscription did not close")
	}
	p.Close()
	wrong, err := New(ctx, Options{HWND: hwnd, PID: 1})
	if err != nil {
		t.Fatal(err)
	}
	defer wrong.Close()
	if _, err := wrong.Query(ctx, graph.Selector{}); err == nil || !strings.Contains(err.Error(), "owner") {
		t.Fatalf("wrong owner: %v", err)
	}
}

func TestCOMOwnership(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var a apartment
	if err := a.open(false); err != nil {
		t.Fatal(err)
	}
	defer a.close()
	refs := func(o *object) uint32 {
		syscall.SyscallN(o.vt[1], uintptr(unsafe.Pointer(o)))
		return o.release()
	}
	before := [3]uint32{refs(a.client), refs(a.walker), refs(a.cache)}
	for range 32 {
		root, err := a.root(0)
		if err != nil {
			t.Fatal(err)
		}
		describe(root, "uia", "", "root")
		if n := root.release(); n != 0 {
			t.Fatalf("root left %d refs after Release", n)
		}
	}
	after := [3]uint32{refs(a.client), refs(a.walker), refs(a.cache)}
	if before != after {
		t.Fatalf("reference counts changed %v -> %v", before, after)
	}
	t.Logf("COM client, walker and cache reference counts %v -> %v", before, after)
}

func TestPIDLookup(t *testing.T) {
	// EnumWindows invokes the Go callback via the native ABI even if no HWND matches.
	p, err := New(t.Context(), Options{PID: ^uint32(0)})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if nodes, err := p.Query(t.Context(), graph.Selector{}); err == nil || len(nodes) != 0 {
		t.Fatalf("missing PID produced %d nodes: %v", len(nodes), err)
	}
}
