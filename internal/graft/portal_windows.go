package graft

import (
	"syscall"
	"unsafe"
)

var (
	gdi        = syscall.NewLazyDLL("gdi32.dll")
	saveDC     = gdi.NewProc("SaveDC")
	restoreDC  = gdi.NewProc("RestoreDC")
	stock      = gdi.NewProc("GetStockObject")
	selectObj  = gdi.NewProc("SelectObject")
	brushColor = gdi.NewProc("SetDCBrushColor")
	roundRect  = gdi.NewProc("RoundRect")
	font       = gdi.NewProc("CreateFontW")
	deleteObj  = gdi.NewProc("DeleteObject")
	textColor  = gdi.NewProc("SetTextColor")
	bgMode     = gdi.NewProc("SetBkMode")
	drawText   = user32.NewProc("DrawTextW")
)

// PaintPortal paints the opaque chrome beneath the compositor-owned thumbnail.
// The caller fills the rounded exterior with the layer's transparency key.
func PaintPortal(dc uintptr, width, height int32, title string) {
	if width < 132 || height < 56 {
		return
	}
	saved, _, _ := saveDC.Call(dc)
	if saved == 0 {
		return
	}
	defer restoreDC.Call(dc, saved)
	brush, _, _ := stock.Call(18) // DC_BRUSH
	pen, _, _ := stock.Call(8)    // NULL_PEN
	selectObj.Call(dc, brush)
	selectObj.Call(dc, pen)
	box := func(x, y, w, h, curve int32, color uintptr) {
		brushColor.Call(dc, color)
		roundRect.Call(dc, uintptr(x), uintptr(y), uintptr(x+w), uintptr(y+h), uintptr(curve), uintptr(curve))
	}
	const (
		ink  = 0x231c15
		glow = 0xc4f862
	)
	box(0, 0, width, height, 26, 0x615347)
	box(1, 1, width-2, height-2, 24, ink)
	box(7, 39, width-14, height-46, 3, 0x40372f)
	box(13, 11, 17, 17, 6, glow)
	box(15, 13, 13, 13, 4, ink)
	box(20, 18, 13, 11, 4, glow)
	box(width-76, 8, 64, 23, 22, 0x333a20)
	box(width-65, 17, 6, 6, 6, glow)
	bgMode.Call(dc, 1)
	face, _ := syscall.UTF16PtrFromString("Segoe UI")
	label := func(text string, x, end int32, size int32, color uintptr) {
		chars, err := syscall.UTF16FromString(text)
		if err != nil || len(chars) < 2 {
			return
		}
		f, _, _ := font.Call(uintptr(-size), 0, 0, 0, 600, 0, 0, 0, 1, 0, 0, 5, 0, uintptr(unsafe.Pointer(face)))
		if f != 0 {
			old, _, _ := selectObj.Call(dc, f)
			defer deleteObj.Call(f)
			defer selectObj.Call(dc, old)
		}
		textColor.Call(dc, color)
		r := Rect{x, 0, end, 39}
		const centerLine = 0x04 | 0x20 | 0x800 | 0x8000 // VCENTER, SINGLELINE, NOPREFIX, END_ELLIPSIS
		drawText.Call(dc, uintptr(unsafe.Pointer(&chars[0])), uintptr(len(chars)-1), uintptr(unsafe.Pointer(&r)), centerLine)
	}
	label(title, 44, width-84, 15, 0xfff6ec)
	label("LIVE", width-52, width-14, 12, glow)
}
