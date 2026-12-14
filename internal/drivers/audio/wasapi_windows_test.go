//go:build windows

package audio

import (
	"math"
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"voodoo/internal/graph"
)

func processHandles(t *testing.T) uint32 {
	t.Helper()
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	var count uint32
	if ok, _, err := kernel.NewProc("GetProcessHandleCount").Call(uintptr(h), uintptr(unsafe.Pointer(&count))); ok == 0 {
		t.Fatal(err)
	}
	return count
}

func refs(o *object) uint32 {
	syscall.SyscallN(o.vt[1], uintptr(unsafe.Pointer(o)))
	return o.release()
}

func TestWASAPILifecycle(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	mix, err := open(0)
	if err != nil {
		t.Fatal(err)
	}
	w := mix.(*wasapi)
	defer w.close()
	if err := w.discover(); err != nil {
		t.Fatal(err)
	}
	samples, err := w.sample()
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("actual render sessions %d", len(samples))
	for _, s := range samples {
		if len(s.id) != 32 || s.name == "" || s.peak < 0 || s.peak > 1 || s.volume < 0 || s.volume > 1 {
			t.Fatal("invalid WASAPI session measurement")
		}
	}
	before := refs(w.devices)
	cold := processHandles(t)
	var start uint32
	for i := range 256 {
		if i == 64 {
			runtime.GC()
			start = processHandles(t)
		}
		if err := w.discover(); err != nil {
			t.Fatal(err)
		}
		if _, err := w.sample(); err != nil {
			t.Fatal(err)
		}
	}
	runtime.GC()
	after, end := refs(w.devices), processHandles(t)
	t.Logf("64 warm-up + 192 measured refreshes, enumerator refs %d -> %d, process handles cold %d, measured %d -> %d", before, after, cold, start, end)
	// Allow up to two 6-handle Windows RPC/threadpool workers; any per-refresh leak adds >=192 handles.
	if before != after || end > start+12 {
		t.Error("unbalanced WASAPI lifecycle")
	}
	if err := w.set(graph.CellRef{Node: "missing"}, 0, 1); err != errConflict {
		t.Fatal(err)
	}
	if processName(0) != "System sounds" || processName(uint32(os.Getpid())) == "" || processName(^uint32(0)) == "" {
		t.Fatal("invalid metadata")
	}
}

func TestWindowsControlABI(t *testing.T) {
	// Only the process lifetime check uses the host. No real output endpoint
	// is ever passed to a setter in this test.
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	pid := uint32(os.Getpid())
	levels := [2]uint32{math.Float32bits(.75), 0}
	var slots [18]uintptr
	slots[14] = syscall.NewCallback(func(_ *object, out *uint32) uintptr { *out = pid; return 0 })
	for i := range 2 {
		slots[3+2*i] = syscall.NewCallback(func(_ *object, value, context uintptr) uintptr {
			if context != 0 {
				return 0x80070057
			}
			levels[i] = uint32(value)
			return 0
		})
		slots[4+2*i] = syscall.NewCallback(func(_ *object, out *uint32) uintptr { *out = levels[i]; return 0 })
	}
	fake := &object{&slots}
	c := channel{session: session{id: "first", pid: pid}, control: fake, volumeControl: fake}
	w := wasapi{pid: pid, process: h, sessions: channels{"first": c}}
	// The simulated COM method re-enters Go and can move the caller's stack.
	var pin runtime.Pinner
	pin.Pin(&w)
	defer pin.Unpin()
	if err := w.set(mute, 0, 1); err != nil || levels[1] != 1 {
		t.Fatal(err, levels)
	}
	if err := w.set(mute, 0, 1); err != errConflict {
		t.Fatal(err)
	}
	if runtime.GOARCH == "amd64" || runtime.GOARCH == "386" {
		if err := w.set(volume, levels[0], math.Float32bits(.25)); err != nil || math.Float32frombits(levels[0]) != .25 {
			t.Fatal(err, levels)
		}
	}
	w.pid++
	if err := w.set(mute, 1, 0); err != errConflict {
		t.Fatal(err)
	}
	w.pid--
	slots[5] = syscall.NewCallback(func(*object, uintptr, uintptr) uintptr { return 0x80070057 })
	if err := w.set(mute, 1, 0); err == nil || levels[1] != 1 {
		t.Fatal(err)
	}
}

func TestNativeProvider(t *testing.T) {
	for _, pid := range []uint32{0, uint32(os.Getpid())} {
		p, err := New(Config{PID: pid})
		if err != nil {
			t.Fatal(err)
		}
		nodes, err := p.Query(t.Context(), graph.Selector{})
		if err != nil {
			p.Close()
			t.Fatal(err)
		}
		for _, node := range nodes {
			if len(node.Cells) != 5 || node.Cells[3].Writable || node.Cells[4].Writable {
				t.Errorf("invalid read-only capabilities")
			}
		}
		if err = p.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if p, err := New(Config{PID: ^uint32(0)}); err == nil {
		p.Close()
		t.Fatal("accepted invalid PID")
	}
}

func TestMissingAudioInterface(t *testing.T) {
	// Simulate an unavailable endpoint or control. The callbacks return
	// success but leave their output interface pointers unset.
	var slots [18]uintptr
	slots[0] = syscall.NewCallback(func(*object, *syscall.GUID, **object) uintptr { return 0 })
	slots[3] = syscall.NewCallback(func(*object, uintptr, uintptr, **object) uintptr { return 0 })
	fake := &object{&slots}
	if _, err := fake.query(&iidControl); err == nil {
		t.Error("accepted nil control")
	}
	if err := interfaceResult("GetItem", 0, nil); err == nil {
		t.Error("accepted nil item")
	}
	if err := interfaceResult("GetItem", 0x80070057, fake); err == nil {
		t.Error("ignored failed HRESULT")
	}
	w := wasapi{devices: fake}
	if err := w.discover(); err == nil {
		t.Error("accepted nil endpoint list")
	}
}
