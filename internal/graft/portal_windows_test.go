package graft

import (
	"errors"
	"os"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestOwnedPortal(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	create := user32.NewProc("CreateWindowExW")
	destroy := user32.NewProc("DestroyWindow")
	resources := user32.NewProc("GetGuiResources")
	dcFor := user32.NewProc("GetDC")
	releaseDC := user32.NewProc("ReleaseDC")
	handles := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessHandleCount")
	census := func() [3]uint32 {
		var count uint32
		if ok, _, err := handles.Call(^uintptr(0), uintptr(unsafe.Pointer(&count))); ok == 0 {
			t.Fatal(err)
		}
		gdi, _, _ := resources.Call(^uintptr(0), 0)
		user, _, _ := resources.Call(^uintptr(0), 1)
		return [3]uint32{count, uint32(gdi), uint32(user)}
	}
	// Two hidden top-level windows keep all compositing in this process.
	window := func() uintptr {
		cls, _ := syscall.UTF16PtrFromString("STATIC")
		hwnd, _, err := create.Call(0x08000000, uintptr(unsafe.Pointer(cls)), 0, 0x80000000, 0, 0, 624, 432, 0, 0, 0, 0)
		if hwnd == 0 {
			t.Fatal(err)
		}
		return hwnd
	}
	dest := window()
	defer destroy.Call(dest)
	src := window()
	defer destroy.Call(src)
	dc, _, err := dcFor.Call(dest)
	if dc == 0 {
		t.Fatal(err)
	}
	defer releaseDC.Call(dest, dc)
	start := Active()
	opts := Options{Fit: "cover", ClientOnly: true, Opacity: 255, Destination: Rect{8, 40, 344, 229}}
	for _, pair := range [][2]uintptr{{0, src}, {dest, dest}, {dest, 0}, {0x7fffffff, src}, {dest, 0x7fffffff}} {
		if th, err := Attach(pair[0], pair[1], opts); err == nil {
			th.Close()
			t.Fatal("accepted invalid windows")
		}
	}
	for _, o := range []Options{{Fit: "stretch"}, {Source: Rect{Right: 1, Bottom: 1}, Fit: "cover"}, {Destination: Rect{Left: -1, Right: 1, Bottom: 1}}} {
		if th, err := Attach(dest, src, o); err == nil {
			th.Close()
			t.Fatal("accepted invalid geometry")
		}
	}
	if Active() != start {
		t.Fatal("failed attach leaked a thumbnail")
	}
	cycle := func() {
		th, err := Attach(dest, src, opts)
		if err != nil {
			t.Fatal(err)
		}
		defer th.Close()
		if Active() != start+1 || th.Closed() {
			t.Fatal("missing registration")
		}
		current := opts
		if err := th.resolve(&current); err != nil || current.Source != (Rect{0, 40, 624, 391}) {
			t.Fatalf("client crop %+v, %v", current.Source, err)
		}
		if err := th.Refresh(); err != nil {
			t.Fatal(err)
		}
		if err := th.Update(Options{Fit: "cover", Opacity: 220}); err != nil {
			t.Fatal(err)
		}
		if err := th.Update(Options{Opacity: 255, Destination: opts.Destination}); err != nil {
			t.Fatal(err)
		}
		if err := th.Refresh(); err != nil {
			t.Fatal(err)
		}
		PaintPortal(dc, 352, 237, "Window Portal")
		if err := th.Close(); err != nil || !th.Closed() || Active() != start {
			t.Fatal("thumbnail teardown", err)
		}
		if !errors.Is(th.Update(opts), os.ErrClosed) {
			t.Fatal("updated a closed thumbnail")
		}
		if err := th.Refresh(); err != nil {
			t.Fatal(err)
		}
	}
	PaintPortal(dc, 12, 30, "short")
	// Warm the compositor and Go's GC workers before measuring process-wide handles.
	cold := census()
	for range 64 {
		cycle()
	}
	runtime.GC()
	before := census()
	t.Logf("initial process/GDI/USER %v, warmed %v", cold, before)
	for i := range 96 {
		cycle()
		if i%24 == 23 {
			t.Logf("checkpoint %d: %v", i+1, census())
		}
	}
	runtime.GC()
	after := census()
	t.Logf("96 DWM registrations and portal paints; process/GDI/USER %v -> %v, active DWM %d -> %d", before, after, start, Active())
	if after[1] > before[1] || after[2] > before[2] || after[0] > before[0]+16 || Active() != start {
		t.Fatal("native resources did not return to baseline")
	}
}
