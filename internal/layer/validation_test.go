package layer

import (
	"context"
	"errors"
	"math"
	"strings"
	"sync"
	"testing"

	"voodoo/internal/graft"
)

func TestOverlayPreflight(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if o, err := AttachPresence(ctx, 1); o != nil || !errors.Is(err, context.Canceled) {
		t.Fatal(o, err)
	}
	for _, hwnd := range []uintptr{0, 0xffff} {
		if o, err := Attach(t.Context(), hwnd, Options{}); o != nil || err == nil {
			t.Fatal(hwnd, o, err)
		}
	}
	limit := strings.Repeat("💡", 256)
	if !validText(limit) || validText(limit+"a") || validText("a\x00b") || validText("\xff") {
		t.Fatal("text byte boundary")
	}
	for _, opts := range []Options{
		{Width: -1}, {Height: 16385}, {Text: limit + "a"}, {Dock: "center"}, {Frame: "portal"},
		{PaintFrame: func(uintptr, int32, int32, string) {}},
	} {
		if o, err := Attach(t.Context(), 1, opts); o != nil || err == nil || errors.Is(err, errors.ErrUnsupported) {
			t.Fatal(o, err)
		}
	}
}

func TestPresenceValidationAndCoalescing(t *testing.T) {
	roster := Presence{Code: "ABC123", Count: 1}
	roster.Peers[0] = Cursor{ID: "a", Name: strings.Repeat("界", 24), X: 0, Y: 1, Visible: true}
	// An unchanged frame must never signal the platform wake handle.
	current := roster
	o := Overlay{hud: &current, wake: 1, text: "ready"}
	if err := o.SetPresence(roster); err != nil {
		t.Fatal(err)
	}
	if err := o.SetText("ready"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []func(*Presence){
		func(p *Presence) { p.Count = -1 }, func(p *Presence) { p.Count = 9 }, func(p *Presence) { p.Code = "short" },
		func(p *Presence) { p.Peers[0].ID = "" }, func(p *Presence) { p.Peers[0].Name += "!" },
		func(p *Presence) { p.Peers[0].X = math.NaN() }, func(p *Presence) { p.Peers[0].Y = math.Inf(1) },
		func(p *Presence) { p.Peers[0].X = -0.01 }, func(p *Presence) { p.Peers[0].Y = 1.01 },
	} {
		invalid := roster
		bad(&invalid)
		if o.SetPresence(invalid) == nil || current != roster {
			t.Fatal("invalid roster changed overlay")
		}
	}
}

func TestClosedOverlayConcurrentCalls(t *testing.T) {
	done := make(chan struct{})
	close(done)
	stopped := errors.New("paint failed")
	o := Overlay{done: done, stopping: true, err: stopped}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if !errors.Is(o.Close(), stopped) || o.Done() != done || o.SetText("closed") == nil || o.SetPresence(Presence{Code: "123456"}) == nil {
				t.Error("closed overlay accepted updates or lost error")
			}
			if _, err := o.Graft(1, graft.Options{}); err == nil {
				t.Error("closed graft")
			}
		})
	}
	wg.Wait()
}
