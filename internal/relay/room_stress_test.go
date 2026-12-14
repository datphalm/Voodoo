package relay_test

import (
	"fmt"
	"sync"
	"testing"

	"voodoo/internal/relay"
)

func TestStressConcurrentRooms(t *testing.T) {
	ctx, s, secret := start(t, relay.Config{})
	ready := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 8 {
		code := fmt.Sprintf("ROOM%02d", i)
		host := join(t, ctx, s, code, secret)
		wg.Go(func() {
			<-ready
			peer, err := relay.Join(ctx, s.URL(), code, relay.RoomToken(secret, code))
			if err != nil {
				t.Error(err)
				return
			}
			defer peer.Close()
			hello, err := host.Read(ctx)
			if err != nil || hello.Type != "join" || hello.PeerID != peer.ID() {
				t.Errorf("unexpected join in %s: %+v (%v)", code, hello, err)
				return
			}
			for j := range 16 {
				data := fmt.Sprintf(`["%s",%d]`, code, j)
				if err := host.SendTo(ctx, peer.ID(), "tick", []byte(data)); err != nil {
					t.Error(err)
					return
				}
				msg, err := peer.Read(ctx)
				if err != nil || msg.Type != "msg" || msg.Room != code || msg.From != host.ID() || msg.To != peer.ID() || string(msg.Data) != data {
					t.Errorf("unexpected delivery in %s: %+v (%v)", code, msg, err)
					return
				}
				_ = s.Stats()
			}
		})
	}
	close(ready)
	wg.Wait()
	// Concurrent Close must wait for the remaining connected hosts.
	for range 4 {
		wg.Go(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got := s.Stats(); got != (relay.Stats{}) {
		t.Fatalf("relay retained rooms after close: %+v", got)
	}
}
