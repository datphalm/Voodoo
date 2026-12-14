package layer

import (
	"context"
	"errors"
	"unicode/utf8"
)

type Cursor struct {
	ID, Name string
	X, Y     float64
	Visible  bool
}

type Presence struct {
	Code     string
	Conflict bool
	Count    int
	Peers    [8]Cursor
}

func AttachPresence(ctx context.Context, target uintptr) (*Overlay, error) {
	return Attach(ctx, target, Options{Opacity: 255, presence: true})
}

// A complete value crosses the thread boundary. Stale animation frames
// coalesce into the latest peer positions without blocking the relay.
func (o *Overlay) SetPresence(next Presence) error {
	if next.Count < 0 || next.Count > len(next.Peers) || len(next.Code) != 6 || !validText(next.Code) {
		return errors.New("invalid presence roster")
	}
	for _, p := range next.Peers[:next.Count] {
		if p.ID == "" || len(p.ID) > 60 || p.Name == "" || !validText(p.Name) || utf8.RuneCountInString(p.Name) > 24 || !(p.X >= 0 && p.X <= 1 && p.Y >= 0 && p.Y <= 1) {
			return errors.New("invalid remote cursor")
		}
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.hud == nil || o.stopping || o.wake == 0 {
		return errors.New("presence overlay unavailable")
	}
	if *o.hud == next {
		return nil
	}
	*o.hud = next
	return o.signal()
}
