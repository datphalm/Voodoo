package layer

import (
	"sync"
	"syscall"
	"unsafe"
)

var (
	gdi          = syscall.NewLazyDLL("gdi32.dll")
	brushColor   = gdi.NewProc("SetDCBrushColor")
	stock        = gdi.NewProc("GetStockObject")
	selectObject = gdi.NewProc("SelectObject")
	setBGMode    = gdi.NewProc("SetBkMode")
	setTextColor = gdi.NewProc("SetTextColor")
	beginPaint   = user32.NewProc("BeginPaint")
	endPaint     = user32.NewProc("EndPaint")
	fillRect     = user32.NewProc("FillRect")
	drawText     = user32.NewProc("DrawTextW")
	readText     = user32.NewProc("GetWindowTextW")
	defaultProc  = user32.NewProc("DefWindowProcW")
)

type paintStruct struct {
	dc              uintptr
	erase           int32
	bounds          rect
	restore, update int32
	reserved        [32]byte
}

var frames sync.Map
var getClientRect = user32.NewProc("GetClientRect")

var windowProc = syscall.NewCallback(func(hwnd uintptr, msg uint32, wp, lp uintptr) uintptr {
	switch msg {
	case 0x84: // WM_NCHITTEST
		return ^uintptr(0)
	case 0x21: // WM_MOUSEACTIVATE
		return 3
	case 0x0f: // WM_PAINT
		paint(hwnd)
		return 0
	}
	r, _, _ := defaultProc.Call(hwnd, uintptr(msg), wp, lp)
	return r
})

func paint(hwnd uintptr) {
	var p paintStruct
	dc, _, _ := beginPaint.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	if dc == 0 {
		return
	}
	defer endPaint.Call(hwnd, uintptr(unsafe.Pointer(&p)))
	frame, _ := frames.Load(hwnd)
	opts, _ := frame.(Options)
	if opts.presence {
		return
	}
	const dcBrush, defaultFont = 18, 17
	brush, _, _ := stock.Call(dcBrush)
	brushColor.Call(dc, colorKey)
	fillRect.Call(dc, uintptr(unsafe.Pointer(&p.bounds)), brush)

	var buf [1025]uint16
	n, _, _ := readText.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	if opts.PaintFrame != nil {
		var r rect
		if ok, _, _ := getClientRect.Call(hwnd, uintptr(unsafe.Pointer(&r))); ok != 0 {
			opts.PaintFrame(dc, r.right, r.bottom, syscall.UTF16ToString(buf[:]))
		}
		return
	}
	if n == 0 {
		return
	}
	font, _, _ := stock.Call(defaultFont)
	old, _, _ := selectObject.Call(dc, font)
	defer selectObject.Call(dc, old)
	setBGMode.Call(dc, 1)
	setTextColor.Call(dc, 0xf1f5f8)
	const singleLine, noPrefix, measure = 0x20, 0x800, 0x400
	var label rect
	drawText.Call(dc, uintptr(unsafe.Pointer(&buf[0])), n, uintptr(unsafe.Pointer(&label)), singleLine|noPrefix|measure)
	panel := rect{right: label.right + 24, bottom: label.bottom + 16}
	brushColor.Call(dc, 0x292019)
	fillRect.Call(dc, uintptr(unsafe.Pointer(&panel)), brush)
	panel.right = 3
	brushColor.Call(dc, 0xaee357)
	fillRect.Call(dc, uintptr(unsafe.Pointer(&panel)), brush)
	label.left, label.top, label.right, label.bottom = 12, 8, label.right+12, label.bottom+8
	drawText.Call(dc, uintptr(unsafe.Pointer(&buf[0])), n, uintptr(unsafe.Pointer(&label)), singleLine|noPrefix)
}
