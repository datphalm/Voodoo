package layer

import (
	"testing"
	"unsafe"

	"voodoo/internal/graft"
)

// Keep both fixture HWNDs off the desktop and never activate them. Exercise
// actual WinEvent/DWM hide, resize, restore and close on a negative origin.
func TestPortalSourceRestore(t *testing.T) {
	target, source := hiddenHost(t), hiddenHost(t)
	resize := func(h uintptr, x, y, w, height int32, flags uintptr) {
		t.Helper()
		if ok, _, e := positionWindow.Call(h, 0, uintptr(x), uintptr(y), uintptr(w), uintptr(height), noZOrder|noActivate|flags); ok == 0 {
			t.Fatal(e)
		}
	}
	const x, y = -26000, -25000
	resize(target, x, y, 480, 270, 0)
	resize(source, x+100, y+100, 250, 160, 0)
	o, err := Attach(t.Context(), target, Options{
		Dock: "bottom-right", Frame: "portal", Width: 160, Height: 100, Opacity: 255, PaintFrame: graft.PaintPortal,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	th, err := o.Graft(source, graft.Options{Fit: "cover", ClientOnly: true, Opacity: 255})
	if err != nil {
		t.Fatal(err)
	}
	defer th.Close()
	shown := func() bool {
		v, _, _ := visible.Call(o.HWND())
		return v != 0
	}
	resize(target, x, y, 480, 270, showWindow)
	resize(source, x+100, y+100, 250, 160, showWindow)
	within(t, "visible portal", shown)
	var dock rect
	getRect.Call(o.HWND(), uintptr(unsafe.Pointer(&dock)))
	if dock != (rect{x + 300, y + 150, x + 460, y + 250}) {
		t.Fatal("negative desktop coordinates", dock)
	}
	hide := func() { within(t, "hidden portal", func() bool { return !shown() }) }
	resize(source, x+100, y+100, 250, 160, hideWindow)
	hide()
	resize(source, x+100, y+100, 280, 170, showWindow)
	within(t, "restored portal", shown)
	resize(source, x+100, y+100, 0, 0, 0)
	hide()
	if th.Closed() {
		t.Fatal("transient zero size released the DWM registration")
	}
	resize(source, x+100, y+100, 320, 140, 0)
	within(t, "restored after empty client", shown)
	resize(target, x, y, 480, 270, hideWindow)
	hide()
	resize(target, x, y, 480, 270, showWindow)
	within(t, "restored target", shown)
	show := user32.NewProc("ShowWindow")
	const showMinNoActive, showNoActivate = 7, 4
	for _, h := range []uintptr{source, target} {
		show.Call(h, showMinNoActive)
		if iconic, _, _ := minimized.Call(h); iconic == 0 {
			t.Fatal("fixture did not minimize")
		}
		hide()
		if th.Closed() {
			t.Fatal("minimizing released the DWM registration")
		}
		show.Call(h, showNoActivate)
		within(t, "restored after minimizing", shown)
	}
	if ok, _, e := destroyWindow.Call(source); ok == 0 {
		t.Fatal(e)
	}
	within(t, "release after source close", th.Closed)
	hide()
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
}
