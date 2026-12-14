package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestStressBusPublishAndSubscriptions(t *testing.T) {
	s := startTestServer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	info := s.Info()
	opts := websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + info.Token}}}
	const peers, messages = 8, 64
	var clients [peers]*websocket.Conn
	for i := range clients {
		c, _, err := websocket.Dial(ctx, info.WSURL+"/ws/bus", &opts)
		if err != nil {
			t.Fatal(err)
		}
		defer c.CloseNow()
		clients[i] = c
		// Use a private echo to confirm subscription order, with no sleeps.
		private := fmt.Sprintf("private%d", i)
		for _, frame := range []string{
			`{"type":"subscribe","topic":"beat:*"}`,
			`{"type":"subscribe","topic":"*:tick"}`,
			`{"type":"subscribe","topic":"` + private + `"}`,
			`{"type":"publish","topic":"` + private + `","data":true}`,
		} {
			if err := c.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
				t.Fatal(err)
			}
		}
		if readWSJSON(t, ctx, c)["topic"] != private {
			t.Fatal("private subscription crossed peers")
		}
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for _, c := range clients {
		wg.Go(func() {
			<-start
			for range 8 {
				for _, frame := range []string{`{"type":"subscribe","topic":"aux"}`, `{"type":"unsubscribe","topic":"aux"}`} {
					if err := c.Write(ctx, websocket.MessageText, []byte(frame)); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	for id := range messages {
		wg.Go(func() {
			<-start
			if n := s.Publish("beat:tick", "test", json.RawMessage(strconv.Itoa(id))); n != peers {
				t.Errorf("event %d reached %d peers", id, n)
			}
		})
	}
	close(start)
	wg.Wait()
	s.Publish("beat:end", "test", nil)
	for _, c := range clients {
		var seen [messages]bool
		for range messages {
			event := readWSJSON(t, ctx, c)
			id, ok := event["data"].(float64)
			if !ok || id < 0 || id >= messages || seen[int(id)] || event["topic"] != "beat:tick" {
				t.Fatalf("lost, duplicate or unexpected bus event: %v", event)
			}
			seen[int(id)] = true
		}
		if readWSJSON(t, ctx, c)["topic"] != "beat:end" {
			t.Fatal("overlapping patterns caused extra delivery")
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := s.Status(); got.BusPeers != 0 || got.BusTopics != 0 {
		t.Fatalf("leaked %d peers or %d subscriptions", got.BusPeers, got.BusTopics)
	}
}
