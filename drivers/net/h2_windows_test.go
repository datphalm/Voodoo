//go:build windows && amd64

package main

import (
	"errors"
	"strings"
	"testing"

	"voodoo/internal/vdp"
)

type h2Trace struct {
	netTrace
	ALPN, TLSVersion              string
	StreamID                      uint32
	RequestFrames, ResponseFrames []h2Frame
}

func checkH2Frames(t *testing.T, streamID uint32, frames []h2Frame, wireSize, bodySize int) {
	t.Helper()
	if len(frames) < 2 || frames[0].Type != "HEADERS" || frames[0].Length == 0 ||
		frames[0].Flags != 4 || frames[len(frames)-1].Flags != 1 {
		t.Fatalf("missing HTTP/2 headers or end-of-stream on %d: %+v", streamID, frames)
	}
	var total, data int
	for i, f := range frames {
		if f.StreamID != streamID || i > 0 && (f.Type != "DATA" || i < len(frames)-1 && f.Flags != 0) {
			t.Fatalf("unexpected stream %d framing: %+v", streamID, frames)
		}
		total += f.Length + 9
		if f.Type == "DATA" {
			data += f.Length
		}
	}
	if total != wireSize || data != bodySize {
		t.Fatalf("stream %d wire %d/%d, DATA %d/%d", streamID, total, wireSize, data, bodySize)
	}
}

func TestHTTP2Loopback(t *testing.T) {
	s := startNetE2E(t, buildNetE2E(t))
	const body = ` {"message":"hello","id":9007199254740993,"nested":{"message":"hello"}} `
	var count int
	var seen h2Trace
	exchange := func(input, want string) {
		t.Helper()
		e := s.action("exchange", object{"backend": "go", "protocol": "h2", "body": input})
		r := loopJSON[h2Trace](t, e.Value)
		if r.Backend != "go" || r.Protocol != "h2" || r.Thumbprint != s.server.Thumbprint ||
			r.ALPN != "h2" || r.TLSVersion != "TLS1.3" || r.StreamID != uint32(2*count+1) ||
			r.Original != input || r.Sent != want || r.Received != want || r.Changed != (input != want) {
			t.Fatalf("unexpected HTTP/2 observation on exchange %d stream %d", count, r.StreamID)
		}
		checkH2Frames(t, r.StreamID, r.RequestFrames, r.RequestBytes, len(want))
		checkH2Frames(t, r.StreamID, r.ResponseFrames, r.ResponseBytes, len(want))
		count++
		seen = r
	}
	exchange(body, body)
	t.Logf("TLS %s ALPN %s request %+v response %+v", seen.TLSVersion, seen.ALPN, seen.RequestFrames, seen.ResponseFrames)
	change := s.action("rule.add", Rule{"message", "hello", "雪 is green", "http"})
	exchange(body, strings.Replace(body, "hello", "雪 is green", 1))
	s.undo(change.UndoID)
	exchange(body, body)
	// A WS-only rule must leave the HTTP/2 body intact. An oversize
	// rewrite must fail without consuming a stream ID.
	ws := s.action("rule.add", Rule{"message", "hello", "unrelated", "ws"})
	exchange(body, body)
	s.undo(ws.UndoID)
	huge := s.action("rule.add", Rule{"message", "hello", strings.Repeat("z", maxJSONBody-16), "http"})
	var rpc *vdp.RPCError
	if _, err := s.invoke("exchange", object{"backend": "go", "protocol": "h2", "body": body}); !errors.As(err, &rpc) || rpc.Code != -32602 {
		t.Fatalf("oversize transform did not fail preflight: %v", err)
	}
	s.undo(huge.UndoID)
	// More than a default HTTP/2 receive window in each direction.
	full := strings.Replace(body, "hello", strings.Repeat("z", maxJSONBody-len(body)+5), 1)
	for range 12 {
		exchange(full, full)
	}
	exchange(body, body)
	status := loopJSON[struct {
		PID                               uint32
		H2, Active, Connections, HTTP, WS int
	}](t, s.read("server"))
	if status.PID != s.server.PID || status.Active != 5 || status.Connections != 5 || status.H2 != count || status.HTTP != 0 || status.WS != 0 {
		t.Fatalf("unexpected server counters %+v", status)
	}
	history := loopJSON[[]h2Trace](t, s.read("trace"))
	if len(history) != 4 || history[3].StreamID != seen.StreamID || history[3].Received != body || len(history[3].ResponseFrames) == 0 {
		t.Fatal("missing HTTP/2 trace")
	}
	if len(loopJSON[[]Rule](t, s.read("rules"))) != 0 {
		t.Fatal("rollback left active rules")
	}
	t.Logf("%d echoes over one extra connection, final stream %d, restored JSON and empty rule table", count, seen.StreamID)
	s.close()
}
