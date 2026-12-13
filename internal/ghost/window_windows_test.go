package ghost

import (
	"context"
	"runtime"
	"syscall"
	"testing"
	"unsafe"
)

func TestDispatchToHiddenWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for _, h := range []uintptr{0, 0xffff, 0x7fffffff} {
		if _, err := NewWindow(h); err == nil {
			t.Fatalf("allowed %#x", h)
		}
	}
	cls, _ := syscall.UTF16PtrFromString("STATIC")
	hwnd, _, err := user32.NewProc("CreateWindowExW").Call(0x08000000, uintptr(unsafe.Pointer(cls)), 0, 0x80000000, 0, 0, 200, 140, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	destroy := user32.NewProc("DestroyWindow")
	defer func() {
		if hwnd != 0 {
			destroy.Call(hwnd)
		}
	}()
	w, err := NewWindow(hwnd)
	if err != nil {
		t.Fatal(err)
	}
	var d Dispatcher = w
	ctx := t.Context()
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if d.Click(canceled, 5, 3) == nil || d.Click(ctx, 200, 50) == nil || d.Text(ctx, "\x00") == nil || d.Key(ctx, "Mystery") == nil {
		t.Fatal("accepted invalid input")
	}
	if err := d.Click(ctx, 25, 42); err != nil {
		t.Fatal(err)
	}
	if err := d.Key(ctx, "ArrowLeft"); err != nil {
		t.Fatal(err)
	}
	if err := d.Text(ctx, "A😄"); err != nil {
		t.Fatal(err)
	}
	peek := user32.NewProc("PeekMessageW")
	for _, want := range []struct {
		id uint32
		wp uintptr
	}{{0x201, 1}, {0x202, 0}, {0x100, 37}, {0x101, 37}, {0x102, 'A'}, {0x102, 0xd83d}, {0x102, 0xde04}} {
		var msg struct {
			hwnd    uintptr
			id      uint32
			wp, lp  uintptr
			time    uint32
			x, y    int32
			private uint32
		}
		if ok, _, _ := peek.Call(uintptr(unsafe.Pointer(&msg)), hwnd, 0x100, 0x210, 1); ok == 0 || msg.id != want.id || msg.wp != want.wp {
			t.Fatalf("message %+v, want %+v", msg, want)
		}
		if msg.id >= 0x200 && msg.lp != 25|42<<16 {
			t.Fatalf("wrong position %x", msg.lp)
		}
		if msg.id == 0x101 && msg.lp&(3<<30) != 3<<30 {
			t.Fatalf("missing release flags %x", msg.lp)
		}
	}
	if f, _, _ := user32.NewProc("GetForegroundWindow").Call(); f == hwnd {
		t.Fatal("dispatched window became foreground")
	}
	if ok, _, err := destroy.Call(hwnd); ok == 0 {
		t.Fatal(err)
	}
	hwnd = 0
	if err := d.Key(ctx, "Enter"); err == nil {
		t.Fatal("accepted input to destroyed window")
	}
}
