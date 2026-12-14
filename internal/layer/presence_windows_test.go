package layer

import (
	"context"
	"math"
	"runtime"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graft"
)

func TestPresenceCompositor(t *testing.T) {
	host := hiddenHost(t)
	o, err := AttachPresence(t.Context(), host)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	invalid := Presence{Code: "ROOM00", Count: 1}
	if o.SetPresence(invalid) == nil {
		t.Fatal("empty cursor")
	}
	next := Presence{Code: "ROOM00", Count: 1, Peers: [8]Cursor{{ID: "a", Name: "Mira", X: .2, Y: .25, Visible: true}}}
	invalid = next
	invalid.Peers[0].X = math.NaN()
	if o.SetPresence(invalid) == nil {
		t.Fatal("NaN cursor")
	}
	if o.SetPresence(Presence{Code: "bad"}) == nil {
		t.Fatal("bad roster")
	}
	if _, err := o.Graft(host, graft.Options{}); err == nil {
		t.Fatal("graft on presence")
	}
	if err := o.SetPresence(next); err != nil {
		t.Fatal(err)
	}
	if err := o.SetPresence(next); err != nil {
		t.Fatal(err)
	}
	time.Sleep(35 * time.Millisecond)
	for i := range 18 {
		next.Peers[0].X = .2 + float64(i)/24
		next.Conflict = i > 12
		if err := o.SetPresence(next); err != nil {
			t.Fatal(err)
		}
		time.Sleep(4 * time.Millisecond)
	}
	time.Sleep(70 * time.Millisecond)
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if o.SetPresence(next) == nil {
		t.Fatal("late update")
	}
}

func TestFrameDockAndSourceEvents(t *testing.T) {
	h := hiddenHost(t)
	for _, opts := range []Options{{Dock: "x"}, {Frame: "x"}, {Frame: "portal"}} {
		if o, err := Attach(t.Context(), h, opts); err == nil {
			o.Close()
			t.Fatal("invalid frame accepted")
		}
	}
	var painted atomic.Bool
	o, err := Attach(t.Context(), h, Options{Dock: "bottom-right", Frame: "portal", Width: 160, Height: 90, Opacity: 255, Text: "demo", PaintFrame: func(dc uintptr, w, h int32, s string) {
		if dc != 0 && w == 160 && h == 90 && s == "demo" {
			painted.Store(true)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	if o.SetPresence(Presence{Code: "ROOM00"}) == nil {
		t.Fatal("paint mode crossed")
	}
	bounds := func() rect { var r rect; getRect.Call(o.HWND(), uintptr(unsafe.Pointer(&r))); return r }
	if got := bounds(); got != (rect{150, 90, 310, 180}) {
		t.Fatal(got)
	}
	invalidate.Call(o.HWND(), 0, 0)
	user32.NewProc("SendMessageW").Call(o.HWND(), 15, 0, 0)
	if !painted.Load() {
		t.Fatal("portal painter skipped")
	}
	source := hiddenHost(t)
	thumb, err := o.Graft(source, graft.Options{Opacity: 255})
	if err != nil {
		t.Fatal(err)
	}
	defer thumb.Close()
	hooksFor := func() int {
		n := 0
		hooks.Range(func(_, v any) bool {
			if v.(*binding).Overlay == o {
				n++
			}
			return true
		})
		return n
	}
	within(t, "source hook registration", func() bool { return hooksFor() == 5 })
	positionWindow.Call(h, 0, 50, 80, 550, 340, noZOrder|noActivate)
	positionWindow.Call(source, 0, 70, 120, 300, 300, noZOrder|noActivate)
	within(t, "redock", func() bool { return bounds() == (rect{420, 310, 580, 400}) })
	if ok, _, err := destroyWindow.Call(source); ok == 0 {
		t.Fatal(err)
	}
	within(t, "source cleanup", func() bool { return thumb.Closed() && hooksFor() == 4 })
	if err := o.Close(); err != nil {
		t.Fatal(err)
	}
	if hooksFor() != 0 {
		t.Fatal("source hook leaked")
	}
}

func TestPresencePixelsAndBalance(t *testing.T) {
	host := hiddenHost(t)
	o, err := AttachPresence(t.Context(), host)
	if err != nil {
		t.Fatal(err)
	}
	defer o.Close()
	var s presenceSurface
	defer s.close()
	if s.resize(8192, 8192) == nil {
		t.Fatal("oversized bitmap")
	}
	p := Presence{Code: "DEMO00", Count: 1, Peers: [8]Cursor{{ID: "one", Name: "Mira", X: .1, Y: .1, Visible: true}}}
	draw := func() bool {
		moving, err := s.draw(o.HWND(), 320, 180, p)
		if err != nil {
			t.Fatal(err)
		}
		return moving
	}
	draw()
	translucent, opaque := 0, 0
	for _, v := range s.pixels {
		a := v >> 24
		if a == 255 {
			opaque++
		} else if a > 0 {
			translucent++
		}
		for j := 0; j < 24; j += 8 {
			if v>>j&255 > a {
				t.Fatalf("invalid premultiplication %08x", v)
			}
		}
	}
	if opaque < 4000 || translucent < 20 {
		t.Fatalf("opaque=%d antialiased=%d", opaque, translucent)
	}
	p.Peers[0].X = .85
	if !draw() {
		t.Fatal("new position snapped")
	}
	for i := 0; draw(); i++ {
		if i > 20 {
			t.Fatal("interpolation never settled")
		}
	}
	p.Peers[0].Visible = false
	p.Conflict = true
	draw()
	for _, v := range s.pixels[:320*90] {
		if v != 0 {
			t.Fatal("cursor trails")
		}
	}
	s.close()
	// Warm separate Go GC workers before sampling the process handle table.
	runtime.GC()
	before := measure(t)
	for batch := range 4 {
		for range 12 {
			draw()
			s.close()
		}
		after := measure(t)
		t.Logf("%d DIB/font/DC cycles: before %+v after %+v", (batch+1)*12, before, after)
		if before.gdi < after.gdi || before.user < after.user {
			t.Fatal("presence leaked GDI or USER resources")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := AttachPresence(ctx, host); err == nil {
		t.Fatal("canceled attach")
	}
}
