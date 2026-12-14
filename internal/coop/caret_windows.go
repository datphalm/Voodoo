package coop

import (
	"syscall"
	"unsafe"
)

var (
	user         = syscall.NewLazyDLL("user32.dll")
	windowThread = user.NewProc("GetWindowThreadProcessId")
	guiThread    = user.NewProc("GetGUIThreadInfo")
	ancestor     = user.NewProc("GetAncestor")
	screen       = user.NewProc("ClientToScreen")
	windowRect   = user.NewProc("GetWindowRect")
)

// GUITHREADINFO coordinates belong to the caret owner, not the top-level
// window. Do not report another document when focus moves within the process.
func caret(hwnd uintptr) (float64, float64, bool) {
	tid, _, _ := windowThread.Call(hwnd, 0)
	if tid == 0 {
		return 0, 0, false
	}
	var info struct {
		size, flags                               uint32
		active, focus, capture, menu, move, caret uintptr
		box                                       [4]int32
	}
	info.size = uint32(unsafe.Sizeof(info))
	if ok, _, _ := guiThread.Call(tid, uintptr(unsafe.Pointer(&info))); ok == 0 || info.caret == 0 {
		return 0, 0, false
	}
	if root, _, _ := ancestor.Call(info.caret, 2); root != hwnd {
		return 0, 0, false
	}
	var r [4]int32
	if ok, _, _ := windowRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok == 0 || r[0] >= r[2] || r[1] >= r[3] {
		return 0, 0, false
	}
	if ok, _, _ := screen.Call(info.caret, uintptr(unsafe.Pointer(&info.box))); ok == 0 {
		return 0, 0, false
	}
	x, y := float64(info.box[0]-r[0])/float64(r[2]-r[0]), float64(info.box[1]-r[1])/float64(r[3]-r[1])
	if x < 0 || x > 1 || y < 0 || y > 1 {
		return 0, 0, false
	}
	return x, y, true
}
