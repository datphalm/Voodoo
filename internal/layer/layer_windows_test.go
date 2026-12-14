package layer

import (
	"context"
	"os"
	"runtime"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graft"
)

var (
	isWindow    = user32.NewProc("IsWindow")
	resources   = user32.NewProc("GetGuiResources")
	handleCount = kernel32.NewProc("GetProcessHandleCount")
	foreground  = user32.NewProc("GetForegroundWindow")
)

// No visible window, physical input, or external desktop application is needed.
func hiddenHost(t *testing.T) uintptr {
	t.Helper()
	runtime.LockOSThread()
	t.Cleanup(runtime.UnlockOSThread)
	if dpiContext.Find() == nil {
		if old, _, _ := dpiContext.Call(^uintptr(3)); old != 0 {
			t.Cleanup(func() { dpiContext.Call(old) })
		}
	}
	class, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, err := createWindow.Call(exNoActivate, uintptr(unsafe.Pointer(class)), 0, popup, 10, 20, 320, 180, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if ok, _, _ := isWindow.Call(hwnd); ok != 0 {
			if ok, _, err := destroyWindow.Call(hwnd); ok == 0 {
				t.Error(err)
			}
		}
	})
	return hwnd
}

func within(t *testing.T, what string, check func() bool) {
	t.Helper()
	limit := time.Now().Add(3 * time.Second)
	for !check() {
		if time.Now().After(limit) {
			t.Fatal("timeout waiting for", what)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestOverlayThumbnailLifecycle(t *testing.T) {
	target := hiddenHost(t)
	if _, err := WindowForPID(os.Getpid()); err == nil {
		t.Fatal("selected a hidden window")
	}
	if _, err := Attach(t.Context(), 0, Options{}); err == nil {
		t.Fatal("accepted null HWND")
	}
	if _, err := Attach(t.Context(), 0x7fffffff, Options{}); err == nil {
		t.Fatal("accepted invalid HWND")
	}
	o, err := Attach(t.Context(), target, Options{X: 9, Y: 7, Opacity: 222, Text: "test"})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	hwnd := o.HWND()
	const want = exLayered | exTransparent | exNoActivate | exToolWindow
	if style, _, _ := getStyle.Call(hwnd, ^uintptr(19)); style&want != want {
		t.Fatalf("overlay style %#x", style)
	}
	if vis, _, _ := visible.Call(hwnd); vis != 0 {
		t.Fatal("overlay became visible over hidden host")
	}
	if fg, _, _ := foreground.Call(); fg == hwnd || fg == target {
		t.Fatal("overlay stole focus")
	}
	bounds := func() rect {
		var r rect
		if ok, _, err := getRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 {
			t.Fatal(err)
		}
		return r
	}
	if got := bounds(); got != (rect{19, 27, 339, 207}) {
		t.Fatal("initial layout", got)
	}
	if err := o.SetText("Active · 60 Hz"); err != nil {
		t.Fatal(err)
	}
	within(t, "text update", func() bool {
		var buf [32]uint16
		readText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
		return syscall.UTF16ToString(buf[:]) == "Active · 60 Hz"
	})

	thumb, err := o.Graft(target, graft.Options{Opacity: 255})
	if err != nil {
		t.Fatal(err)
	}
	defer thumb.Close()
	if err := thumb.Update(graft.Options{Destination: graft.Rect{Right: 160, Bottom: 90}, Source: graft.Rect{Left: 10, Top: 5, Right: 200, Bottom: 100}, Opacity: 128, ClientOnly: true}); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := positionWindow.Call(target, 0, 110, 140, 300, 150, noZOrder|noActivate); ok == 0 {
		t.Fatal(err)
	}
	within(t, "automatic WinEvent move", func() bool { return bounds() == (rect{119, 147, 419, 297}) })
	if err := thumb.Update(graft.Options{Opacity: 200}); err != nil {
		t.Fatal(err)
	}
	if err := thumb.Close(); err != nil {
		t.Fatal(err)
	}
	if err := thumb.Update(graft.Options{Opacity: 255}); err == nil {
		t.Fatal("updated unregistered thumbnail")
	}
	if err := thumb.Close(); err != nil {
		t.Fatal(err)
	}

	bound, err := o.Graft(target, graft.Options{Opacity: 255})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = o.Graft(target, graft.Options{Opacity: 255}); err == nil {
		t.Fatal("accepted duplicate registration")
	}
	if ok, _, err := destroyWindow.Call(target); ok == 0 {
		t.Fatal(err)
	}
	select {
	case <-o.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("EVENT_OBJECT_DESTROY did not shut down overlay")
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if !bound.Closed() {
		t.Fatal("automatic thumbnail cleanup failed")
	}
	if err := o.SetText("late"); err == nil {
		t.Fatal("accepted text on a closed overlay")
	}
	if live, _, _ := isWindow.Call(hwnd); live != 0 {
		t.Fatal("overlay still exists")
	}
	hooks.Range(func(k, v any) bool { t.Error("hook survived teardown", k); return true })
}

type counts struct {
	gdi, user  uintptr
	handles    uint32
	goroutines int
}

func measure(t *testing.T) counts {
	proc, _ := syscall.GetCurrentProcess()
	var c counts
	c.gdi, _, _ = resources.Call(uintptr(proc), 0)
	c.user, _, _ = resources.Call(uintptr(proc), 1)
	if ok, _, err := handleCount.Call(uintptr(proc), uintptr(unsafe.Pointer(&c.handles))); ok == 0 {
		t.Fatal(err)
	}
	c.goroutines = runtime.NumGoroutine()
	return c
}

func TestHiddenLayerPreservesZOrder(t *testing.T) {
	target := hiddenHost(t)
	overlay := hiddenHost(t)
	// Place both windows on the test thread, with the layer below its host.
	if ok, _, err := positionWindow.Call(overlay, target, 0, 0, 1, 1, noActivate); ok == 0 {
		t.Fatal(err)
	}
	b := &binding{Overlay: &Overlay{hwnd: overlay}, target: target}
	b.thread, _, _ = getThread.Call(target, uintptr(unsafe.Pointer(&b.pid)))
	if err := b.layout(Options{}); err != nil {
		t.Fatal(err)
	}
	if prev, _, _ := getWindow.Call(target, 3); prev == overlay {
		t.Fatal("hidden layer moved above its host")
	}
}

func TestOverlayResourceBalance(t *testing.T) {
	target := hiddenHost(t)
	cycle := func(i int) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		o, err := Attach(ctx, target, Options{Width: 160, Height: 90, Opacity: 210})
		if err != nil {
			t.Fatal(err)
		}
		defer o.Close()
		thumb, err := graft.Attach(o.HWND(), target, graft.Options{Opacity: 255})
		if err != nil {
			t.Fatal(err)
		}
		if err := thumb.Close(); err != nil {
			t.Fatal(err)
		}
		if i%2 == 0 {
			cancel()
			select {
			case <-o.Done():
			case <-time.After(3 * time.Second):
				t.Fatal("context cancellation did not close overlay")
			}
		} else {
			var wg sync.WaitGroup
			for range 4 {
				wg.Go(func() {
					_ = o.SetText("running")
					if err := o.Close(); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
		}
		if err := o.Close(); err != nil {
			t.Fatal(err)
		}
		if ok, _, _ := isWindow.Call(o.HWND()); ok != 0 {
			t.Fatal("HWND leaked")
		}
	}
	for i := range 8 {
		cycle(i)
	}
	// Done closes just before the locked pump goroutine exits. Allow Windows
	// to retire its thread and release the thread-local message queue.
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	before := measure(t)
	for i := range 16 {
		cycle(i)
	}
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	mid := measure(t)
	for i := range 16 {
		cycle(16 + i)
	}
	runtime.GC()
	time.Sleep(50 * time.Millisecond)
	after := measure(t)
	t.Logf("32 cycles: before %+v mid %+v after %+v", before, mid, after)
	if mid.gdi > before.gdi || after.gdi > before.gdi ||
		mid.user > before.user || after.user > before.user ||
		mid.goroutines > before.goroutines || after.goroutines > before.goroutines ||
		after.handles > before.handles+8 ||
		(mid.handles > before.handles+4 && after.handles > mid.handles) {
		t.Error("resource count grew")
	}
	hooks.Range(func(k, v any) bool { t.Error("hook survived teardown", k); return true })
}

func TestOwnedWindowSelectionAndInvalidUpdates(t *testing.T) {
	if _, err := WindowForPID(0); err == nil {
		t.Fatal("zero process ID")
	}
	visibleHost := func() uintptr {
		hwnd := hiddenHost(t)
		x := int32(-30000)
		if ok, _, err := positionWindow.Call(hwnd, 0, uintptr(x), uintptr(x), 100, 60, noZOrder|noActivate|showWindow); ok == 0 {
			t.Fatal(err)
		}
		return hwnd
	}
	host := visibleHost()
	if got, err := WindowForPID(os.Getpid()); err != nil || got != host {
		t.Fatal(got, err)
	}
	o, err := Attach(t.Context(), host, Options{Text: "same"})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if o.SetText("same") != nil || o.SetText("bad\x00text") == nil {
		t.Fatal("text limits")
	}
	if got, err := WindowForPID(os.Getpid()); err != nil || got != host {
		t.Fatal("overlay selected as target", got, err)
	}
	visibleHost()
	if _, err := WindowForPID(os.Getpid()); err == nil {
		t.Fatal("ambiguous window")
	}
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := o.Graft(host, graft.Options{}); err == nil {
		t.Fatal("closed overlay accepted graft")
	}
	if _, err := Attach(t.Context(), host, Options{Width: 16384, Height: 16384}); err == nil {
		t.Fatal("oversized area")
	}
}
