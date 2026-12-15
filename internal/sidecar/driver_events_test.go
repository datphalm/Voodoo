package sidecar

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/graph"
)

func TestDriverEventProjection(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	url := info.WSURL + "/ws/bus?driverEvents=1"
	if bad, res, err := websocket.Dial(ctx, url, nil); err == nil {
		bad.CloseNow()
		t.Fatal("accepted unauthenticated driver subscription")
	} else if res == nil || res.StatusCode != http.StatusUnauthorized {
		t.Fatalf("missing authentication failure: %v", err)
	}
	connect := func(url, ready string) *websocket.Conn {
		t.Helper()
		opts := websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + info.Token}}}
		c, _, err := websocket.Dial(ctx, url, &opts)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		for _, topic := range []string{"native.*", "net.*", "vm.*", "gfx.*", ready} {
			frame, _ := json.Marshal(map[string]string{"type": "subscribe", "topic": topic})
			if err := c.Write(ctx, websocket.MessageText, frame); err != nil {
				t.Fatal(err)
			}
		}
		// The private echo is a barrier for both subscriptions and spoof attempts.
		for _, topic := range []string{"native.rollback", "net.trace", "vm.mutate", "vm.watch", "gfx.swap", ready} {
			frame, _ := json.Marshal(map[string]string{"type": "publish", "topic": topic, "data": "do-not-disclose"})
			if err := c.Write(ctx, websocket.MessageText, frame); err != nil {
				t.Fatal(err)
			}
		}
		if got := readWSJSON(t, ctx, c); got["topic"] != ready {
			t.Fatal("spoofed WebSocket driver event", got)
		}
		return c
	}
	legacy := connect(info.WSURL+"/ws/bus", "legacy")
	opted := connect(url, "opted")
	for i, tc := range []struct{ provider, topic string }{
		{"native", "native.rollback"}, {"net", "net.trace"}, {"vm", "vm.mutate"}, {"vm", "vm.watch"}, {"gfx", "gfx.swap"},
	} {
		seq := uint64(i + 1)
		req := doAuthedReq(t, http.MethodPost, info.URL+"/api/bus", info.Token, map[string]string{"topic": tc.topic, "data": "do-not-disclose"})
		req.Body.Close()
		if req.StatusCode != http.StatusForbidden {
			t.Fatalf("reserved HTTP publish returned %d", req.StatusCode)
		}
		e := graph.Event{Topic: tc.topic, Node: "foreign/other", Cell: "do-not-disclose", Data: json.RawMessage(`{"rule":"do-not-disclose"}`), Diff: &graph.GraphDiff{}}
		s.PublishDriverEvent("local", e, 999)
		e.Node = graph.NodeID(tc.provider + "/do-not-disclose")
		safe := SanitizeDriverEvent(e)
		if safe.Data != nil || safe.Diff != nil || safe.Cell != "" || !reflect.DeepEqual(safe, SanitizeDriverEvent(safe)) {
			t.Fatal("unsafe or non-idempotent host projection")
		}
		var summary map[string]any
		expected := map[string]any{"sequence": float64(seq), "driver": tc.provider, "event": tc.topic}
		if err := json.Unmarshal(s.PublishDriverEvent("local", e, seq), &summary); err != nil || !reflect.DeepEqual(summary, expected) {
			t.Fatal("unexpected Studio summary", summary, err)
		}
		for _, peer := range []*websocket.Conn{legacy, opted} {
			frame := readWSJSON(t, ctx, peer)
			want := expected
			if peer == legacy {
				want = map[string]any{"sequence": float64(seq)}
			}
			if frame["fromId"] != "host" || frame["topic"] != tc.topic || frame["fromApp"] != "local" || !reflect.DeepEqual(frame["data"], want) {
				t.Fatal("unexpected projection", frame)
			}
		}
	}
}
