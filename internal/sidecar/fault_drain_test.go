package sidecar

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func beginStateUpload(t *testing.T, ctx context.Context, info Info, path string, size int) (net.Conn, *bufio.Reader) {
	t.Helper()
	conn, err := new(net.Dialer).DialContext(ctx, "tcp4", info.Addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	deadline, _ := ctx.Deadline()
	if err := conn.SetDeadline(deadline); err != nil {
		t.Fatal(err)
	}
	_, err = fmt.Fprintf(conn, "PUT %s HTTP/1.1\r\nHost: %s\r\nX-Voodoo-Token: %s\r\nContent-Type: application/json\r\nContent-Length: %d\r\nExpect: 100-continue\r\n\r\n", path, info.Addr, info.Token, size)
	if err != nil {
		t.Fatal(err)
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusContinue {
		t.Fatalf("before state upload: %d", resp.StatusCode)
	}
	return conn, reader
}

// The server can discard an unused transport on shutdown, but a request
// already reading its body must get the opportunity to finish and persist.
func TestFaultActiveHTTPDrain(t *testing.T) {
	dir := t.TempDir()
	s := startTestServerIn(t, dir)
	info := s.Info()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const path = "/api/state/app/drain"
	const body = `{"data":{"count":37}}`
	conn, reader := beginStateUpload(t, ctx, info, path, len(body))

	closed := make(chan error, 1)
	go func() { closed <- s.Close() }()
	select {
	case <-s.rooms.baseCtx.Done(): // Close started after HTTP 100, before the upload.
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := io.WriteString(conn, body); err != nil {
		t.Fatal(err)
	}
	resp, err := http.ReadResponse(reader, nil)
	if err != nil {
		t.Fatal(err)
	}
	var ack struct{ App, Slot, Rev string }
	err = json.NewDecoder(resp.Body).Decode(&ack)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || err != nil || ack.App != "app" || ack.Slot != "drain" || ack.Rev == "" {
		t.Fatalf("state save during shutdown: %d %+v %v", resp.StatusCode, ack, err)
	}
	if err := <-closed; err != nil {
		t.Fatal(err)
	}
	restarted := startTestServerIn(t, dir)
	var saved struct {
		Data struct{ Count int }
	}
	if err := json.Unmarshal(request(t, restarted.Info(), "GET", path+"?rev="+ack.Rev, "", http.StatusOK), &saved); err != nil || saved.Data.Count != 37 {
		t.Fatalf("persisted revision did not match the acknowledged upload: %+v %v", saved, err)
	}
	if err := restarted.Close(); err != nil {
		t.Fatal(err)
	}
}

// A stalled body must still exhaust the HTTP grace period. Both callers
// should see that failure, even with a hijacked WebSocket to shut down.
func TestFaultStalledHTTPShutdown(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	room := dialTestWS(t, info.WSURL+"/ws/room/drain?token="+info.Token)
	if welcome := readWSJSON(t, ctx, room); welcome["type"] != "welcome" {
		t.Fatal(welcome)
	}
	_, reader := beginStateUpload(t, ctx, info, "/api/state/app/stalled", 1)

	closed := make(chan error, 2)
	for range 2 {
		go func() { closed <- s.Close() }()
	}
	for range 2 {
		select {
		case err := <-closed:
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("shutdown with an unfinished upload: %v", err)
			}
		case <-ctx.Done():
			t.Fatal("shutdown did not force the stalled connection closed")
		}
	}
	if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
		t.Fatalf("stalled upload after shutdown: %v", err)
	}
	if st := s.Status(); st.Rooms != 0 || st.RoomPeers != 0 {
		t.Fatalf("room still registered after shutdown: %+v", st)
	}
}
