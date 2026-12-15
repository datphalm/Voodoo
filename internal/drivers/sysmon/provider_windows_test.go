//go:build windows

package sysmon

import (
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graph"
)

func self(t *testing.T) *monitor {
	t.Helper()
	p, err := New(os.Getpid(), 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	return p.(*monitor)
}

func TestNativeScope(t *testing.T) {
	ctx := t.Context()
	for _, args := range []struct {
		pid      int
		interval time.Duration
	}{
		{-1, time.Second}, {0, time.Second}, {os.Getpid(), time.Millisecond}, {os.Getpid(), 2 * time.Minute},
	} {
		if p, err := New(args.pid, args.interval); p != nil || err == nil {
			t.Fatalf("accepted %+v", args)
		}
	}
	if _, err := openProcess(0); err == nil {
		t.Fatal("opened the idle process")
	}
	m := self(t)
	n, err := m.Query(ctx, graph.Selector{})
	exe, exeErr := os.Executable()
	if err != nil || exeErr != nil || len(n) != 2 || n[0].Name != filepath.Base(exe) || n[1].Parent != n[0].ID ||
		n[0].Kind != graph.VDP || n[0].Provider != "sysmon" || len(n[0].Cells) != 3 || len(n[1].Cells) != 1 {
		t.Fatalf("unexpected graph: %+v %v %v", n, err, exeErr)
	}
	matched, err := m.Query(ctx, graph.Selector{CSS: "process[pid='" + strconv.Itoa(os.Getpid()) + "'] > tcp"})
	if err != nil || len(matched) != 1 || matched[0].ID != "tcp" {
		t.Fatal(matched, err)
	}
	for _, node := range n {
		for _, cell := range node.Cells {
			current, err := m.Read(ctx, graph.CellRef{Node: node.ID, Name: cell.Name})
			if err != nil || current.Writable || current.Revision < cell.Revision || current.Name != cell.Name {
				t.Fatal(current, err)
			}
			switch cell.Name {
			case "pid":
				if string(current.Value) != strconv.Itoa(os.Getpid()) {
					t.Fatal("not scoped to self")
				}
			case "workingSetBytes":
				if value, err := strconv.ParseUint(string(current.Value), 10, 64); err != nil || value == 0 {
					t.Fatal(current, err)
				}
			case "foreground":
				var owner uint32
				hwnd, _, _ := foreground.Call()
				if hwnd != 0 {
					windowPID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
				}
				if string(current.Value) != strconv.FormatBool(owner == uint32(os.Getpid())) {
					t.Fatal("incorrect foreground state")
				}
			case "connections":
				if value, err := strconv.Atoi(string(current.Value)); err != nil || value < 0 {
					t.Fatal(current, err)
				}
			default:
				t.Fatalf("unexpected exported field %q", cell.Name)
			}
		}
	}
	if _, err := m.Read(ctx, graph.CellRef{Node: "tcp", Name: "address"}); err == nil {
		t.Fatal("accepted unknown cell")
	}
	if _, err := m.Invoke(ctx, graph.Action{}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := m.Write(ctx, graph.Write{}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := m.Rollback(ctx, "x"); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if _, err := m.Subscribe(ctx, graph.Subscription{Selector: graph.Selector{CSS: "["}}); err == nil {
		t.Fatal("accepted malformed selector")
	}
	done, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := m.Subscribe(done, graph.Subscription{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := m.Read(done, graph.CellRef{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Query(ctx, graph.Selector{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := m.Subscribe(ctx, graph.Subscription{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
}

func TestNativeHandles(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	handles := kernel.NewProc("GetProcessHandleCount")
	valid := kernel.NewProc("GetHandleInformation")
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	count := func() uint32 {
		var n uint32
		if ok, _, err := handles.Call(uintptr(h), uintptr(unsafe.Pointer(&n))); ok == 0 {
			t.Fatal(err)
		}
		return n
	}
	// Initialize the runtime's Windows GC worker threads before sampling.
	runtime.GC()
	runtime.GC()
	resources := user.NewProc("GetGuiResources")
	gui := func() [2]uintptr {
		gdi, _, _ := resources.Call(uintptr(h), 0)
		user, _, _ := resources.Call(uintptr(h), 1)
		return [2]uintptr{gdi, user}
	}
	warm := self(t)
	if err := warm.Close(); err != nil {
		t.Fatal(err)
	}
	beforeGUI := gui()
	initial := count()
	var samples [4]uint32
	for round := range samples {
		for range 32 {
			p, err := New(os.Getpid(), time.Second)
			if err != nil {
				t.Fatal(err)
			}
			m := p.(*monitor)
			raw := m.handle
			if err := p.Close(); err != nil {
				t.Fatal(err)
			}
			var flags uint32
			if ok, _, _ := valid.Call(uintptr(raw), uintptr(unsafe.Pointer(&flags))); ok != 0 {
				t.Fatal("target handle still open")
			}
		}
		samples[round] = count()
	}
	afterGUI := gui()
	t.Logf("128 native lifecycles, all handles closed, process %d -> %v, GDI/USER %v -> %v", initial, samples, beforeGUI, afterGUI)
	if beforeGUI != afterGUI {
		t.Fatal("native GUI resource drift")
	}
	if samples[3] > samples[0]+4 {
		t.Fatalf("native handle growth %v", samples)
	}
}

func pair(t *testing.T, network, addr string) func() {
	t.Helper()
	ln, err := net.Listen(network, addr)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	a, err := net.DialTimeout(network, ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	b, err := ln.Accept()
	if err != nil {
		a.Close()
		t.Fatal(err)
	}
	t.Cleanup(func() { a.Close(); b.Close() })
	return func() { a.Close(); b.Close() }
}

func nextEvent(t *testing.T, ch <-chan graph.Event, topic string, want string) graph.Event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok || e.Topic != topic || string(e.Data) != want || e.Sequence == 0 {
			t.Fatalf("wanted %s %s, got %+v", topic, want, e)
		}
		return e
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for %s", topic)
	}
	return graph.Event{}
}

func TestLoopbackAndFocusEvents(t *testing.T) {
	m := self(t)
	m.table = make([]byte, 1)
	nodes, err := m.Query(t.Context(), graph.Selector{})
	if err != nil || len(m.table) <= 1 {
		t.Fatal("buffer resize", err)
	}
	base, err := strconv.Atoi(string(nodes[1].Cells[0].Value))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	filter := graph.Subscription{Selector: graph.Selector{CSS: "process > tcp"}, Cells: []graph.CellRef{{Node: "tcp", Name: "connections"}}, Topics: []string{"state.*"}}
	state, err := m.Subscribe(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	filter.Cells[0].Name = "mutated"
	filter.Topics[0] = "mutated"
	alerts, err := m.Subscribe(ctx, graph.Subscription{Topics: []string{"bus.sysmon.connections"}})
	if err != nil {
		t.Fatal(err)
	}
	focus, err := m.Subscribe(ctx, graph.Subscription{Topics: []string{"bus.sysmon.focus"}})
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the focus transition against the real foreground owner
	// without stealing focus from the user's application.
	m.mu.Lock()
	m.last.focused = !m.last.focused
	m.last.workingSet = 0
	err = m.refresh()
	focused := m.last.focused
	m.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	nextEvent(t, focus, "bus.sysmon.focus", strconv.FormatBool(focused))
	for _, endpoint := range [][2]string{{"tcp4", "127.0.0.1:0"}, {"tcp6", "[::1]:0"}} {
		t.Run(endpoint[0], func(t *testing.T) {
			closePair := pair(t, endpoint[0], endpoint[1])
			want := strconv.Itoa(base + 2)
			a := nextEvent(t, state, "state.changed", want)
			b := nextEvent(t, alerts, "bus.sysmon.connections", want)
			if a.Node != "tcp" || a.Cell != "connections" || b.Cell != "" || b.Sequence <= a.Sequence {
				t.Fatal(a, b)
			}
			closePair()
			nextEvent(t, state, "state.changed", strconv.Itoa(base))
			nextEvent(t, alerts, "bus.sysmon.connections", strconv.Itoa(base))
		})
	}
	cancel()
	for _, ch := range []<-chan graph.Event{state, alerts, focus} {
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("event after cancellation")
			}
		case <-time.After(time.Second):
			t.Fatal("subscription did not close")
		}
	}
}

func TestSubscriptionLimitsAndTeardown(t *testing.T) {
	m := self(t)
	var channels []<-chan graph.Event
	for range 64 {
		ch, err := m.Subscribe(t.Context(), graph.Subscription{Topics: []string{"test"}})
		if err != nil {
			t.Fatal(err)
		}
		channels = append(channels, ch)
	}
	if _, err := m.Subscribe(t.Context(), graph.Subscription{}); err == nil {
		t.Fatal("subscription bound ignored")
	}
	m.mu.Lock()
	for range 17 {
		m.emit("test", "process", "", []byte("true"))
	}
	count := len(m.subs)
	m.mu.Unlock()
	if count != 0 {
		t.Fatal("slow subscribers retained")
	}
	for _, ch := range channels {
		if len(ch) != 16 {
			t.Fatal("event queue overflow")
		}
	}
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ch, err := m.Subscribe(ctx, graph.Subscription{})
			if err != nil && !errors.Is(err, graph.ErrClosed) {
				t.Error(err)
			}
			if err == nil {
				cancel()
				for range ch {
				}
			}
		})
	}
	if err := m.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
}

func TestTableBoundaries(t *testing.T) {
	for _, family := range []uintptr{syscall.AF_INET, syscall.AF_INET6} {
		for _, bad := range [][]byte{nil, {1, 0, 0}, {0xff, 0xff, 0xff, 0xff}} {
			if _, err := countEstablished(bad, family, 1); err == nil {
				t.Fatal("accepted truncated TCP table")
			}
		}
		stride, state := 24, 0
		if family == syscall.AF_INET6 {
			stride, state = 56, 48
		}
		buf := make([]byte, 4+3*stride)
		put := binary.LittleEndian.PutUint32
		put(buf, 3)
		for i := range 3 {
			off := 4 + i*stride
			put(buf[off+state:], 5)
			put(buf[off+stride-4:], 7)
		}
		put(buf[4+stride-4:], 8)
		put(buf[4+stride+state:], 2)
		if got, err := countEstablished(buf, family, 7); err != nil || got != 1 {
			t.Fatal(got, err)
		}
		if _, err := countEstablished(buf[:len(buf)-1], family, 7); err == nil {
			t.Fatal("accepted short final row")
		}
	}
}

func TestMonitoredProcessExit(t *testing.T) {
	if os.Getenv("VOODOO_TEST_SYSMON_WAIT") == "1" {
		var b [1]byte
		_, _ = os.Stdin.Read(b[:])
		return
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	child := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestMonitoredProcessExit$")
	child.Env = append(child.Environ(), "VOODOO_TEST_SYSMON_WAIT=1")
	in, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if child.ProcessState == nil {
			in.Close()
			_ = child.Wait()
		}
	}()
	p, err := New(child.Process.Pid, 100*time.Millisecond)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	stream, err := p.Subscribe(ctx, graph.Subscription{Topics: []string{"bus.sysmon.focus"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Query(ctx, graph.Selector{}); !errors.Is(err, os.ErrProcessDone) {
		t.Fatal(err)
	}
	select {
	case _, ok := <-stream:
		if ok {
			t.Fatal("stale process event")
		}
	case <-time.After(time.Second):
		t.Fatal("subscription survived target exit")
	}
}
