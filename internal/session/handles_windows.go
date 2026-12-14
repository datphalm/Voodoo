package session

import (
	"syscall"
	"unsafe"

	"voodoo/internal/graft"
)

func windowPID(hwnd uintptr) uint32 {
	var pid uint32
	syscall.NewLazyDLL("user32.dll").NewProc("GetWindowThreadProcessId").Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

var portalPainter = graft.PaintPortal

var processHandleCount = syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessHandleCount")

func handleCount() int {
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		return 0
	}
	var n uint32
	processHandleCount.Call(uintptr(self), uintptr(unsafe.Pointer(&n)))
	return int(n)
}
