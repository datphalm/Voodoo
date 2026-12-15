package session

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/sidecar"
	"voodoo/internal/studio"
	"voodoo/internal/trace"
)

// Exercise the actual Sidecar control, bus, trace and Studio routes in one
// isolated host. Use a second bus event as a completion barrier for the first.
func TestSessionObservationBoundary(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	sc, err := sidecar.StartServer(sidecar.Config{DataDir: isolatedData(t), Control: New})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := sc.Close(); err != nil {
			t.Error(err)
		}
	}()
	info := sc.Info()
	control := func(op string, args any) json.RawMessage {
		t.Helper()
		data, err := sidecar.Call(ctx, &info, op, args)
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return data
	}
	var view struct{ URL, Token string }
	if json.Unmarshal(control("studio.start", Request{}), &view) != nil ||
		!strings.HasPrefix(view.URL, "http://127.0.0.1:") || view.Token == "" {
		t.Fatal("invalid Studio startup")
	}
	for _, token := range []string{info.Token, view.Token} {
		other := info
		other.ControlToken = token
		if _, err := sidecar.Call(ctx, &other, "trace.start", Request{Target: "local"}); err == nil ||
			strings.Contains(err.Error(), token) || !strings.Contains(err.Error(), "unauthorized") {
			t.Fatal("control accepted an unrelated credential or disclosed it in an error")
		}
	}
	control("trace.start", Request{Target: "local"})
	dial := func() *websocket.Conn {
		t.Helper()
		opts := websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + view.Token}}}
		conn, _, err := websocket.Dial(ctx, "ws"+view.URL[4:]+"/ws/events", &opts)
		if err != nil {
			t.Fatal(err)
		}
		return conn
	}
	live := dial()
	defer live.CloseNow()
	const private = "fixture-do-not-export"
	check := func(data []byte) {
		t.Helper()
		for _, value := range []string{private, info.Token, info.ControlToken, view.Token} {
			if bytes.Contains(data, []byte(value)) {
				t.Fatal("private value reached an observation channel")
			}
		}
	}
	control("mcp.event", studio.Event{Kind: "bus", Name: "query_graph", Status: "ok", Data: raw(private)})
	for _, topic := range []string{"fixture.data", "fixture.done"} {
		body := raw(map[string]any{
			"topic": topic, "app": "local",
			"data": map[string]any{"count": 19, "headers": [][]string{{"Authorization", private}}, "nested": map[string]string{"api_key": private}},
		})
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, info.URL+"/api/bus", bytes.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("X-Voodoo-Token", info.Token)
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		reply, readErr := io.ReadAll(io.LimitReader(res.Body, 4096))
		closeErr := res.Body.Close()
		check(reply)
		var ack struct{ Topic string }
		if res.StatusCode != http.StatusOK || readErr != nil || closeErr != nil ||
			json.Unmarshal(reply, &ack) != nil || ack.Topic != topic {
			t.Fatalf("invalid bus acknowledgement (HTTP %d, read %v, close %v)", res.StatusCode, readErr, closeErr)
		}
	}
	observe := func(conn *websocket.Conn) [][]byte {
		t.Helper()
		var frames [][]byte
		for i, name := range []string{"query_graph", "fixture.data", "fixture.done"} {
			_, data, err := conn.Read(ctx)
			if err != nil {
				t.Fatal(err)
			}
			check(data)
			var e studio.Event
			if json.Unmarshal(data, &e) != nil || e.Sequence != uint64(i+1) || e.Name != name {
				t.Fatalf("unexpected Studio frame %d", i)
			}
			if i == 0 {
				if e.Kind != "mcp" || e.Status != "ok" || e.Data != nil {
					t.Fatal("MCP metadata lost or raw arguments included")
				}
			} else if e.Kind != "bus" || e.Target != "local" ||
				string(e.Data) != `{"count":19,"headers":["[redacted]"],"nested":{"api_key":"[redacted]"}}` {
				t.Fatal("missing or unexpected redacted bus preview")
			}
			frames = append(frames, data)
		}
		return frames
	}
	want := observe(live)
	replay := dial()
	defer replay.CloseNow()
	for i, data := range observe(replay) {
		if !bytes.Equal(data, want[i]) {
			t.Fatalf("Studio changed replayed frame %d", i)
		}
	}
	snapshot := control("trace.stop", Request{Target: "local"})
	check(snapshot)
	var saved trace.TraceSession
	if json.Unmarshal(snapshot, &saved) != nil || len(saved.Events) < 1 ||
		saved.Events[0].Topic != "fixture.data" || len(saved.Events[0].Data) != 0 || len(saved.Hints) != 0 {
		t.Fatal("trace lost event metadata or retained private payload or replay hints")
	}
}
