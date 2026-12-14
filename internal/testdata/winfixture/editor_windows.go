package winfixture

import (
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/uia"
)

var user = syscall.NewLazyDLL("user32.dll")

func Editor(t *testing.T) (uintptr, uintptr, *uia.Provider) {
	t.Helper()
	created := make(chan [2]uintptr)
	done := make(chan struct{})
	go func() {
		runtime.LockOSThread()
		defer close(done)
		create := user.NewProc("CreateWindowExW")
		ptr := func(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }
		root, _, _ := create.Call(0, uintptr(unsafe.Pointer(ptr("#32770"))), uintptr(unsafe.Pointer(ptr("Private note"))), 0xcf0000, 0, 0, 600, 320, 0, 0, 0, 0)
		var editor uintptr
		if root != 0 {
			defer user.NewProc("DestroyWindow").Call(root)
			editor, _, _ = create.Call(0, uintptr(unsafe.Pointer(ptr("EDIT"))), uintptr(unsafe.Pointer(ptr("A note Ω"))), 0x50010004, 8, 8, 530, 220, root, 912, 0, 0)
			user.NewProc("SetWindowPos").Call(root, 0, 0xffff8000, 0xffff8000, 0, 0, 0x55)
		}
		created <- [2]uintptr{root, editor}
		if root == 0 || editor == 0 {
			return
		}
		var msg struct {
			hwnd    uintptr
			id      uint32
			wp, lp  uintptr
			time    uint32
			x, y    int32
			private uint32
		}
		get, dispatch := user.NewProc("GetMessageW"), user.NewProc("DispatchMessageW")
		for {
			ok, _, _ := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
			if int32(ok) <= 0 || msg.id == 0x8001 {
				return
			}
			dispatch.Call(uintptr(unsafe.Pointer(&msg)))
		}
	}()
	w := <-created
	if w[0] == 0 || w[1] == 0 {
		t.Fatal("owned editor creation failed")
	}
	t.Cleanup(func() {
		user.NewProc("PostMessageW").Call(w[0], 0x8001, 0, 0)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			t.Error("editor thread survived")
		}
	})
	p, err := uia.New(t.Context(), uia.Options{HWND: w[0], PID: uint32(os.Getpid()), AllowWrite: true, Depth: 8})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	return w[0], w[1], p
}
