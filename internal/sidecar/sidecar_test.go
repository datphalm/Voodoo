package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/target"
)

func startTestServerIn(t *testing.T, dataDir string) *Server {
	t.Helper()
	s, err := StartServer(Config{Port: 0, DataDir: dataDir})
	if err != nil {
		t.Fatalf("StartServer: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s
}

func startTestServer(t *testing.T) *Server {
	return startTestServerIn(t, t.TempDir())
}

func doAuthedReq(t *testing.T, method, url, token string, body any) *http.Response {
	t.Helper()
	var r io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, r)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	if token != "" {
		req.Header.Set("X-Voodoo-Token", token)
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, url, err)
	}
	return resp
}

func dialTestWS(t *testing.T, wsURL string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		t.Fatalf("websocket.Dial(%s): %v", wsURL, err)
	}
	t.Cleanup(func() { _ = conn.CloseNow() })
	return conn
}

func readWSJSON(t *testing.T, ctx context.Context, c *websocket.Conn) map[string]any {
	t.Helper()
	_, data, err := c.Read(ctx)
	if err != nil {
		t.Fatalf("ws read: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(data, &m); err != nil {
		t.Fatalf("ws unmarshal %q: %v", string(data), err)
	}
	return m
}

func TestAuthCORSAndRedactedStatus(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()

	// Missing and invalid tokens rejected across HTTP and WS.
	for _, tok := range []string{"", "wrong-token"} {
		resp := doAuthedReq(t, http.MethodGet, info.URL+"/api/status", tok, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("token %q status = %d, want 401", tok, resp.StatusCode)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_, wsResp, err := websocket.Dial(ctx, info.WSURL+"/ws/bus?token="+tok, nil)
		cancel()
		if err == nil {
			t.Fatalf("expected WS dial rejection for token %q", tok)
		}
		if wsResp != nil && wsResp.StatusCode != http.StatusUnauthorized {
			t.Fatalf("WS reject status = %d, want 401", wsResp.StatusCode)
		}
	}

	// OPTIONS preflight returns 204 with Chromium Private Network Access header.
	optReq, _ := http.NewRequest(http.MethodOptions, info.URL+"/api/state/discord/hud", nil)
	optResp, err := http.DefaultClient.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS: %v", err)
	}
	optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", optResp.StatusCode)
	}
	if optResp.Header.Get("Access-Control-Allow-Private-Network") != "true" {
		t.Fatalf("missing Access-Control-Allow-Private-Network header")
	}

	// Valid Bearer token works and /api/status never leaks the secret token.
	req, _ := http.NewRequest(http.MethodGet, info.URL+"/api/status", nil)
	req.Header.Set("Authorization", "Bearer "+info.Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/status: %v", err)
	}
	raw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, body = %s", resp.StatusCode, string(raw))
	}
	if strings.Contains(string(raw), info.Token) || strings.Contains(strings.ToLower(string(raw)), "token") {
		t.Fatalf("status output leaked token field: %s", string(raw))
	}
}

func TestRoomBroadcastDirectAndBackpressure(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	p1 := dialTestWS(t, info.WSURL+"/ws/room/arena?token="+info.Token+"&app=discord&name=A&peer=peerA")
	w1 := readWSJSON(t, ctx, p1)
	if w1["type"] != "welcome" || w1["self"].(map[string]any)["id"] != "peerA" {
		t.Fatalf("unexpected p1 welcome: %#v", w1)
	}

	p2 := dialTestWS(t, info.WSURL+"/ws/room/arena?token="+info.Token+"&app=obsidian&name=B&peer=peerB")
	w2 := readWSJSON(t, ctx, p2)
	if w2["type"] != "welcome" || len(w2["peers"].([]any)) != 2 {
		t.Fatalf("unexpected p2 welcome: %#v", w2)
	}
	j1 := readWSJSON(t, ctx, p1)
	if j1["type"] != "join" || j1["peer"].(map[string]any)["id"] != "peerB" {
		t.Fatalf("expected p1 join for peerB, got %#v", j1)
	}

	// Slow stalled peer joins and never reads from its socket.
	slow := dialTestWS(t, info.WSURL+"/ws/room/arena?token="+info.Token+"&app=slow&peer=peerSlow")
	_ = readWSJSON(t, ctx, p1) // peerSlow join
	_ = readWSJSON(t, ctx, p2) // peerSlow join

	// Blast 320 high-frequency frames (> roomDataCap + roomMaxDrops) to trigger slow eviction
	// while proving p1 -> p2 broadcast stays responsive and zero-stall.
	for i := 0; i < 320; i++ {
		frame, _ := json.Marshal(map[string]any{
			"type":  "msg",
			"event": "tick",
			"data":  map[string]any{"i": i},
		})
		if err := p1.Write(ctx, websocket.MessageText, frame); err != nil {
			t.Fatalf("p1 write %d: %v", i, err)
		}
		got := readWSJSON(t, ctx, p2)
		if got["type"] == "leave" {
			got = readWSJSON(t, ctx, p2)
		}
		if got["type"] != "msg" || got["from"] != "peerA" {
			t.Fatalf("unexpected p2 msg at %d: %#v", i, got)
		}
	}

	// Direct message from p2 -> p1.
	dm, _ := json.Marshal(map[string]any{"type": "msg", "to": "peerA", "event": "whisper", "data": "secret"})
	if err := p2.Write(ctx, websocket.MessageText, dm); err != nil {
		t.Fatalf("p2 direct write: %v", err)
	}
	gotDM := readWSJSON(t, ctx, p1)
	if gotDM["type"] == "leave" {
		gotDM = readWSJSON(t, ctx, p1)
	}
	if gotDM["type"] != "msg" || gotDM["to"] != "peerA" || gotDM["data"] != "secret" {
		t.Fatalf("unexpected DM: %#v", gotDM)
	}

	_ = slow.CloseNow()
	_ = p1.Close(websocket.StatusNormalClosure, "")
	_ = p2.Close(websocket.StatusNormalClosure, "")

	// Wait briefly for room cleanup and confirm zero leaked peers.
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if st := s.Status(); st.RoomPeers == 0 && st.Rooms == 0 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatalf("leaked room peers after disconnect: %+v", s.Status())
}

func TestTimeMachineStateStore(t *testing.T) {
	dataDir := t.TempDir()
	s := startTestServerIn(t, dataDir)
	info := s.Info()

	// Save v1 & v2
	r1 := doAuthedReq(t, http.MethodPut, info.URL+"/api/state/discord/hud", info.Token, map[string]any{
		"data": map[string]any{"theme": "dark", "count": 1},
		"meta": map[string]any{"tag": "v1"},
	})
	var s1 map[string]any
	_ = json.NewDecoder(r1.Body).Decode(&s1)
	r1.Body.Close()
	if r1.StatusCode != http.StatusOK || s1["sha256"] == "" {
		t.Fatalf("save v1 failed: %d %#v", r1.StatusCode, s1)
	}
	rev1 := s1["rev"].(string)

	r2 := doAuthedReq(t, http.MethodPut, info.URL+"/api/state/discord/hud", info.Token, map[string]any{
		"data": map[string]any{"theme": "neon", "count": 2},
	})
	var s2 map[string]any
	_ = json.NewDecoder(r2.Body).Decode(&s2)
	r2.Body.Close()

	// Load head and load historical rev1
	headResp := doAuthedReq(t, http.MethodGet, info.URL+"/api/state/discord/hud", info.Token, nil)
	var snap StateSnapshot
	_ = json.NewDecoder(headResp.Body).Decode(&snap)
	headResp.Body.Close()
	if !strings.Contains(string(snap.Data), `"neon"`) {
		t.Fatalf("unexpected head data: %s", string(snap.Data))
	}

	histResp := doAuthedReq(t, http.MethodGet, info.URL+"/api/state/discord/hud?rev="+rev1, info.Token, nil)
	var snap1 StateSnapshot
	_ = json.NewDecoder(histResp.Body).Decode(&snap1)
	histResp.Body.Close()
	if !strings.Contains(string(snap1.Data), `"dark"`) || snap1.Rev != rev1 {
		t.Fatalf("historical load failed: %+v", snap1)
	}

	// Branch at rev1
	brResp := doAuthedReq(t, http.MethodPost, info.URL+"/api/state/discord/hud/branch", info.Token, map[string]any{
		"name": "hud-alt",
		"rev":  rev1,
	})
	brResp.Body.Close()
	if brResp.StatusCode != http.StatusCreated {
		t.Fatalf("branch status = %d", brResp.StatusCode)
	}

	listResp := doAuthedReq(t, http.MethodGet, info.URL+"/api/state/discord", info.Token, nil)
	var listed struct {
		Slots []SlotIndex `json:"slots"`
	}
	_ = json.NewDecoder(listResp.Body).Decode(&listed)
	listResp.Body.Close()
	if len(listed.Slots) != 2 {
		t.Fatalf("expected 2 slots, got %d", len(listed.Slots))
	}

	// Tamper with blob on disk and verify SHA-256 check rejects load.
	tampered, _ := gzipData([]byte(`{"theme":"tampered"}`))
	blobFile := filepath.Join(dataDir, "states", "discord", blobDirName, snap.SHA256+blobSuffix)
	if err := os.WriteFile(blobFile, tampered, 0o600); err != nil {
		t.Fatalf("overwrite blob: %v", err)
	}
	corruptResp := doAuthedReq(t, http.MethodGet, info.URL+"/api/state/discord/hud", info.Token, nil)
	corruptResp.Body.Close()
	if corruptResp.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 on tampered blob, got %d", corruptResp.StatusCode)
	}

	// Delete slots and confirm blob GC cleans up blobs.
	for _, slot := range []string{"hud", "hud-alt"} {
		dr := doAuthedReq(t, http.MethodDelete, info.URL+"/api/state/discord/"+slot, info.Token, nil)
		dr.Body.Close()
		if dr.StatusCode != http.StatusOK {
			t.Fatalf("delete %s = %d", slot, dr.StatusCode)
		}
	}
	blobs, _ := os.ReadDir(filepath.Join(dataDir, "states", "discord", blobDirName))
	if len(blobs) != 0 {
		t.Fatalf("expected blob GC to remove all unreferenced blobs, left=%d", len(blobs))
	}
}

func TestFusionBusWildcardsAndHTTPPublish(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()

	sub := dialTestWS(t, info.WSURL+"/ws/bus?token="+info.Token+"&app=discord")
	pub := dialTestWS(t, info.WSURL+"/ws/bus?token="+info.Token+"&app=obsidian")

	// Overlapping patterns must still deliver each event once per subscriber.
	for _, pat := range []string{"obsidian:*", "*:note"} {
		f, _ := json.Marshal(map[string]any{"type": "subscribe", "topic": pat})
		if err := sub.Write(ctx, websocket.MessageText, f); err != nil {
			t.Fatalf("subscribe: %v", err)
		}
	}
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) && s.Status().BusTopics < 2 {
		time.Sleep(10 * time.Millisecond)
	}

	// Non-matching topic ignored; matching topic delivered once.
	ignoreFrame, _ := json.Marshal(map[string]any{"type": "publish", "topic": "discord:ping", "data": 1})
	_ = pub.Write(ctx, websocket.MessageText, ignoreFrame)

	noteFrame, _ := json.Marshal(map[string]any{"type": "publish", "topic": "obsidian:note", "data": map[string]any{"title": "Hi"}})
	if err := pub.Write(ctx, websocket.MessageText, noteFrame); err != nil {
		t.Fatalf("publish: %v", err)
	}

	ev := readWSJSON(t, ctx, sub)
	if ev["type"] != "event" || ev["topic"] != "obsidian:note" || ev["fromApp"] != "obsidian" {
		t.Fatalf("unexpected bus event: %#v", ev)
	}

	httpPub := doAuthedReq(t, http.MethodPost, info.URL+"/api/bus", info.Token, map[string]any{
		"topic": "obsidian:clip",
		"app":   "cli",
		"data":  "hello",
	})
	httpPub.Body.Close()
	if httpPub.StatusCode != http.StatusOK {
		t.Fatalf("HTTP bus publish = %d", httpPub.StatusCode)
	}
	ev2 := readWSJSON(t, ctx, sub)
	if ev2["topic"] != "obsidian:clip" || ev2["data"] != "hello" {
		t.Fatalf("unexpected HTTP bus event: %#v", ev2)
	}

	_ = sub.Close(websocket.StatusNormalClosure, "")
	_ = pub.Close(websocket.StatusNormalClosure, "")
	for d := time.Now().Add(time.Second); time.Now().Before(d); {
		if s.Status().BusPeers == 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("leaked busPeers: %+v", s.Status())
}

func isolateStateDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, dir)
	}
	return dir
}

func TestRelayForwardingAndSSRFGuardrails(t *testing.T) {
	isolateStateDir(t)
	s := startTestServer(t)
	info := s.Info()

	var redirectSrv *httptest.Server
	redirectSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok":
			w.Header().Set("X-Upstream", "yes")
			_, _ = w.Write([]byte(`{"ok":true}`))
		case "/redir-cdp":
			http.Redirect(w, r, "http://127.0.0.1:9222/json/version", http.StatusFound)
		default:
			http.NotFound(w, r)
		}
	}))
	defer redirectSrv.Close()

	// Normal relay succeeds.
	resp := doAuthedReq(t, http.MethodPost, info.URL+"/api/relay", info.Token, map[string]any{
		"url": redirectSrv.URL + "/ok",
	})
	var relayRes struct {
		Status  int               `json:"status"`
		Headers map[string]string `json:"headers"`
		Body    string            `json:"body"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&relayRes)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || relayRes.Status != 200 || relayRes.Body != `{"ok":true}` {
		t.Fatalf("relay ok failed: code=%d res=%+v", resp.StatusCode, relayRes)
	}

	// Save a synthetic active session port (8123) and prove DialContext blocks it too.
	_ = target.SaveSession(target.Session{AppID: "test", Port: 8123, ExePath: "test.exe"})

	for _, blockedURL := range []string{
		info.URL + "/api/status",                   // self sidecar port
		"http://localhost:9222/json/version",       // hostname -> loopback CDP port
		redirectSrv.URL + "/redir-cdp",             // HTTP redirect -> loopback CDP port
		"http://127.0.0.1:8123/secret",             // active voodoo session port
		"http://169.254.169.254/latest/meta-data/", // cloud/link-local metadata
		"file:///C:/Windows/win.ini",               // non-http scheme
	} {
		r := doAuthedReq(t, http.MethodPost, info.URL+"/api/relay", info.Token, map[string]any{
			"url": blockedURL,
		})
		raw, _ := io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 blocking %q, got %d (%s)", blockedURL, r.StatusCode, string(raw))
		}
	}

	// Verify validateRelayIPPort directly for IPv6 loopback + link-local + non-loopback.
	if err := validateRelayIPPort(net.ParseIP("::1"), 9222, info.Port, nil); err == nil {
		t.Fatalf("expected ::1:9222 to be blocked")
	}
	if err := validateRelayIPPort(net.ParseIP("fe80::1"), 80, info.Port, nil); err == nil {
		t.Fatalf("expected fe80::1 to be blocked")
	}
	if err := validateRelayIPPort(net.ParseIP("93.184.216.34"), 443, info.Port, nil); err != nil {
		t.Fatalf("expected public IPv4 443 allowed, got %v", err)
	}
}

func TestSidecarLifecycleHelpers(t *testing.T) {
	dataDir := isolateStateDir(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		errCh <- ServeForeground(ctx, 0, nil)
	}()

	var info *Info
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		var st *Status
		info, st = Active(ctx)
		if info != nil && st != nil && st.Running {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if info == nil {
		t.Fatalf("sidecar failed to become active in %s", dataDir)
	}

	if _, st, err := Ensure(ctx, info.Port); err != nil || st == nil || !st.Reused {
		t.Fatal("active sidecar not reused", err)
	}
	other := info.Port%65535 + 1
	if _, _, err := Ensure(ctx, other); err == nil {
		t.Fatal("silently switched requested port")
	}
	if ServeForeground(ctx, other, nil) == nil || ServeForeground(ctx, info.Port, nil) != nil {
		t.Fatal("foreground ownership")
	}
	if lock, err := LockStopped(); err == nil {
		lock.Close()
		t.Fatal("recovery started on a live owner")
	}
	st, err := Stop(ctx)
	if err != nil || st.Running {
		t.Fatalf("Stop failed: st=%+v err=%v", st, err)
	}
	select {
	case err := <-errCh:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatalf("ServeForeground error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("ServeForeground did not exit after stop")
	}
	if info2, _ := Active(ctx); info2 != nil {
		t.Fatalf("expected inactive sidecar after stop, got %+v", info2)
	}
	lock, err := LockStopped()
	if err != nil {
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if st, err := Stop(ctx); err != nil || st.Running {
		t.Fatal("repeated stop", err)
	}
}

func TestStaleMetadataCleanup(t *testing.T) {
	isolateStateDir(t)
	s, err := StartServer(Config{DataDir: target.DataDir()})
	if err != nil {
		t.Fatal(err)
	}
	info := s.Info()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(target.DataDir(), infoFile)
	if err := target.AtomicWriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if _, err := Stop(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("stale metadata remained: %v", err)
	}
}
