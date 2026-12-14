package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestDecodeFrameAdmission(t *testing.T) {
	for _, tc := range []struct {
		self, frame string
		ok          bool
	}{
		{"", `{"type":"welcome","room":"ROOM42","peerId":"self","peers":["x"]}`, true},
		{"", `{"type":"welcome","room":"ROOM42","peerId":"self","peers":["x","x"]}`, false},
		{"", `{"type":"welcome","room":"ROOM42","peerId":"self","peers":["self"]}`, false},
		{"", `{"type":"join","room":"ROOM42","peerId":"x"}`, false},
		{"self", `{"type":"welcome","room":"ROOM42","peerId":"x"}`, false},
		{"self", `{"type":"join","room":"ROOM42","peerId":"x"}`, true},
		{"self", `{"type":"leave","room":"ROOM42","peerId":"self"}`, false},
		{"self", `{"type":"join","room":"ROOM42","peerId":"bad!"}`, false},
		{"self", `{"type":"other","room":"ROOM42","peerId":"x"}`, false},
		{"self", `{"type":"msg","room":"ROOM42","from":"x","data":null}`, true},
		{"self", `{"type":"msg","room":"ROOM42","from":"x","to":"self","data":"ok"}`, true},
		{"self", `{"type":"msg","room":"ROOM42","from":"x","to":"other","data":"private"}`, false},
		{"self", `{"type":"msg","room":"OTHER1","from":"x","data":1}`, false},
		{"self", `{"type":"msg","room":"ROOM42","from":"x","data":"` + "\xff" + `"}`, false},
		{"self", `{"type":"msg","room":"ROOM42","from":"x","data":"` + strings.Repeat("x", MaxFrameBytes) + `"}`, false},
	} {
		_, err := decodeFrame([]byte(tc.frame), "ROOM42", tc.self)
		if (err == nil) != tc.ok {
			t.Errorf("decode %.90q as %q: %v", tc.frame, tc.self, err)
		}
	}
}

func TestNativeRelayGuards(t *testing.T) {
	s, err := Listen(Config{Token: strings.Repeat("k", 32)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if s.http.ReadHeaderTimeout <= 0 || s.http.ReadTimeout <= 0 || s.http.MaxHeaderBytes > 8192 || s.http.MaxHeaderBytes == 0 {
		t.Fatal("missing handshake bounds")
	}
	for _, name := range []string{"Origin", "Sec-Fetch-Mode", "Sec-Fetch-Site", "Authorization"} {
		r := httptest.NewRequest("GET", "/ws/room/ROOM42", nil)
		r.Host = s.host
		auth := "Bearer " + RoomToken(s.cfg.Token, "ROOM42")
		r.Header.Add("Authorization", auth)
		r.Header.Add(name, "")
		w := httptest.NewRecorder()
		s.serve(w, r)
		want := http.StatusForbidden
		if name == "Authorization" {
			want = http.StatusUnauthorized
		}
		if w.Code != want || strings.Contains(w.Body.String(), auth) {
			t.Errorf("accepted or disclosed %s (%d)", name, w.Code)
		}
	}
	// Exhaust the handshake budget deterministically with a frozen clock.
	var b bucket
	now := time.Unix(123, 0)
	for range 32 {
		if !b.allow(now, 32) {
			t.Fatal("premature throttling")
		}
	}
	if b.allow(now, 32) || !b.allow(now.Add(time.Second), 32) {
		t.Fatal("handshake budget not enforced")
	}
}

func TestRelayClientLimitsAndCloseReason(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const secret = "sensitive-close-reason"
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		if err := c.Write(ctx, websocket.MessageText, []byte(`{"type":"welcome","room":"ROOM42","peerId":"self"}`)); err != nil {
			t.Error(err)
			return
		}
		c.Close(websocket.StatusNormalClosure, secret)
	}))
	defer s.Close()
	client, err := Join(ctx, "ws"+strings.TrimPrefix(s.URL, "http"), "ROOM42", strings.Repeat("k", 32))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if _, err = client.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure || strings.Contains(err.Error(), secret) {
		t.Fatalf("unexpected close: %v", err)
	}
}

func TestRelayWireSizeBoundary(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, err := Listen(Config{Token: strings.Repeat("k", 32)})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	join := func() *Client {
		c, err := Join(ctx, s.URL(), "ROOM42", s.cfg.Token)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a := join()
	defer a.Close()
	b := join()
	defer b.Close()
	base, _ := json.Marshal(Frame{Type: "msg", Room: a.room, From: a.id, To: b.id, Data: json.RawMessage(`""`)})
	data := json.RawMessage(`"` + strings.Repeat("x", MaxFrameBytes-len(base)) + `"`)
	if err = a.SendTo(ctx, b.ID(), "", append(data, ' ')); err != nil {
		t.Fatal("maximum JSON payload should fit after compaction", err)
	}
	got, err := b.Read(ctx)
	if err != nil || !bytes.Equal(got.Data, data) {
		t.Fatal("lost maximum payload", err)
	}
	for _, bad := range []json.RawMessage{bytes.Replace(data, []byte("x"), []byte("xx"), 1), {'"', '\xff', '"'}} {
		if err = a.SendTo(ctx, b.ID(), "", bad); err == nil {
			t.Fatal("accepted oversized or invalid UTF-8 frame")
		}
	}
	if err = a.SendTo(ctx, "?", "", data); err == nil {
		t.Fatal("accepted invalid destination")
	}
}
