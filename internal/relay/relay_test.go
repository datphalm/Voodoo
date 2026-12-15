package relay_test

import (
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/relay"
	"voodoo/internal/sidecar"
)

func start(t *testing.T, cfg relay.Config) (context.Context, *relay.Server, string) {
	t.Helper()
	cfg.Token = rand.Text() + rand.Text()
	s, err := relay.Listen(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx, s, cfg.Token
}

func join(t *testing.T, ctx context.Context, s *relay.Server, code, token string) *relay.Client {
	t.Helper()
	c, err := relay.Join(ctx, s.URL(), code, token)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	return c
}

func recv(t *testing.T, ctx context.Context, c *relay.Client, kind string) relay.Frame {
	t.Helper()
	f, err := c.Read(ctx)
	if err != nil || f.Type != kind {
		t.Fatalf("want %s, got %+v (%v)", kind, f, err)
	}
	return f
}

func waitStats(t *testing.T, s *relay.Server, rooms, peers int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if s.Stats() == (relay.Stats{Rooms: rooms, Peers: peers}) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("want %d rooms, %d peers, got %+v", rooms, peers, s.Stats())
}

func TestRooms(t *testing.T) {
	ctx, s, token := start(t, relay.Config{})
	code := relay.NewCode()
	if len(code) != 6 || !strings.HasPrefix(s.URL(), "ws://127.0.0.1:") {
		t.Fatal("unsafe defaults")
	}
	a := join(t, ctx, s, code, token)
	b := join(t, ctx, s, code, relay.RoomToken(token, code))
	if f := recv(t, ctx, a, "join"); f.PeerID != b.ID() || f.Room != code {
		t.Fatal(f)
	}
	c := join(t, ctx, s, code, token)
	recv(t, ctx, a, "join")
	recv(t, ctx, b, "join")
	d := join(t, ctx, s, "OTHER1", token)
	waitStats(t, s, 2, 4)
	msg := json.RawMessage(`{"x":2}`)
	if err := a.Send(ctx, "cursor", msg); err != nil {
		t.Fatal(err)
	}
	for _, p := range []*relay.Client{b, c} {
		f := recv(t, ctx, p, "msg")
		if f.From != a.ID() || f.Event != "cursor" || string(f.Data) != string(msg) {
			t.Fatalf("bad broadcast: %+v", f)
		}
	}
	if err := b.SendTo(ctx, c.ID(), "private", msg); err != nil {
		t.Fatal(err)
	}
	if f := recv(t, ctx, c, "msg"); f.To != c.ID() || f.From != b.ID() {
		t.Fatal(f)
	}
	c.Close()
	if f := recv(t, ctx, a, "leave"); f.PeerID != c.ID() {
		t.Fatal(f)
	}
	recv(t, ctx, b, "leave")
	e := join(t, ctx, s, "OTHER1", token)
	if f := recv(t, ctx, d, "join"); f.PeerID != e.ID() {
		t.Fatal("cross-room broadcast")
	}
	a.Close()
	b.Close()
	d.Close()
	e.Close()
	waitStats(t, s, 0, 0)
}

func TestAuthenticationAndOrigins(t *testing.T) {
	ctx, s, token := start(t, relay.Config{})
	code := "ABC123"
	endpoint := s.URL() + "/ws/room/" + code
	good := "Bearer " + relay.RoomToken(token, code)
	for _, tt := range []struct {
		auth, origin, host, suffix string
		status                     int
	}{
		{"", "", "", "", 401},
		{"Bearer " + token, "", "", "", 401},
		{"Bearer " + relay.RoomToken(token, "OTHER1"), "", "", "", 401},
		{good, "https://example.test", "", "", 403},
		{good, "null", "", "", 403},
		{good, "", "invalid.test", "", 403},
		{good, "", "", "?url=https://example.test", 404},
		{good, "", "", "?token=invalid", 404},
		{good, "", "", "%2f", 404},
	} {
		h := make(http.Header)
		if tt.auth != "" {
			h.Set("Authorization", tt.auth)
		}
		if tt.origin != "" {
			h.Set("Origin", tt.origin)
		}
		c, resp, err := websocket.Dial(ctx, endpoint+tt.suffix, &websocket.DialOptions{Host: tt.host, HTTPHeader: h})
		if err == nil {
			c.CloseNow()
			t.Fatal("unexpected upgrade")
		}
		if resp == nil || resp.StatusCode != tt.status {
			t.Fatalf("want %d, got %+v, %v", tt.status, resp, err)
		}
	}
	if _, err := relay.Join(ctx, s.URL(), code, rand.Text()+rand.Text()); err == nil || !strings.Contains(err.Error(), "401") {
		t.Fatal("bad token admitted", err)
	}
	waitStats(t, s, 0, 0)
}

func TestEvictionAndLimits(t *testing.T) {
	ctx, s, token := start(t, relay.Config{IdleTimeout: 250 * time.Millisecond, MaxRooms: 1, MaxPeers: 2})
	a := join(t, ctx, s, "ABC123", token)
	if c, err := relay.Join(ctx, s.URL(), "NEW123", token); err == nil {
		c.Close()
		t.Fatal("room cap bypassed")
	}
	b := join(t, ctx, s, "ABC123", token)
	recv(t, ctx, a, "join")
	if c, err := relay.Join(ctx, s.URL(), "ABC123", token); err == nil {
		c.Close()
		t.Fatal("peer cap bypassed")
	}
	waitStats(t, s, 0, 0)
	for _, c := range []*relay.Client{a, b} {
		if _, err := c.Read(ctx); err == nil {
			t.Fatal("idle peer survived eviction")
		}
	}
	join(t, ctx, s, "ABC123", token)
	waitStats(t, s, 1, 1)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	waitStats(t, s, 0, 0)
}

func TestFrameAndRateLimits(t *testing.T) {
	ctx, s, token := start(t, relay.Config{Rate: 1})
	code := "ABC123"
	a := join(t, ctx, s, code, token)
	if err := a.Send(ctx, "oversized", json.RawMessage("\""+strings.Repeat("z", relay.MaxFrameBytes)+"\"")); err == nil {
		t.Fatal("client admitted large message")
	}
	for i := 0; i < 3; i++ {
		_ = a.Send(ctx, "cursor", json.RawMessage("true"))
	}
	waitStats(t, s, 0, 0)
	c, _, err := websocket.Dial(ctx, s.URL()+"/ws/room/"+code, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + relay.RoomToken(token, code)}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if _, _, err := c.Read(ctx); err != nil {
		t.Fatal(err)
	}
	raw := []byte(`{"type":"msg","data":"` + strings.Repeat("X", relay.MaxFrameBytes) + `"}`)
	_ = c.Write(ctx, websocket.MessageText, raw)
	if _, _, err := c.Read(ctx); err == nil {
		t.Fatal("server admitted oversized frame")
	}
	waitStats(t, s, 0, 0)
}

func TestRelayBasePath(t *testing.T) {
	ctx, s, token := start(t, relay.Config{})
	for _, suffix := range []string{"/room", "//", "/../", "/%2F", "?", "#"} {
		if c, err := relay.Join(ctx, s.URL()+suffix, "ABC123", token); err == nil {
			c.Close()
			t.Fatal("accepted non-root relay base", suffix)
		} else if err.Error() != "invalid relay address" {
			t.Fatalf("%q: expected rejection before dialing, got %v", suffix, err)
		}
	}
	c, err := relay.Join(ctx, s.URL()+"/", "ABC123", token)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNoForwardingOrRedirect(t *testing.T) {
	ctx, s, token := start(t, relay.Config{})
	for _, addr := range []string{"http://127.0.0.1:80", "ws://host.test", "ws://user:pass@127.0.0.1:1", "wss://169.254.169.254", "wss://[::ffff:10.0.0.1]", "wss://0.0.0.0", "wss://10.0.0.1", "wss://172.16.12.1", "wss://100.64.12.1", s.URL() + "/foo", s.URL() + "?token=x", s.URL() + "#frag"} {
		if c, err := relay.Join(ctx, addr, "ABC123", token); err == nil {
			c.Close()
			t.Fatal("unsafe address", addr)
		}
	}
	if s, err := relay.Listen(relay.Config{Addr: "0.0.0.0:0", Token: token}); err == nil {
		s.Close()
		t.Fatal("plaintext WAN enabled")
	}
	if s, err := relay.Listen(relay.Config{Token: "short"}); err == nil {
		s.Close()
		t.Fatal("weak token")
	}
	var redirected atomic.Bool
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Store(true) }))
	defer target.Close()
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer src.Close()
	if c, err := relay.Join(ctx, "ws"+strings.TrimPrefix(src.URL, "http"), "ABC123", token); err == nil {
		c.Close()
		t.Fatal("redirect accepted")
	}
	if redirected.Load() {
		t.Fatal("contacted redirect destination")
	}
}

func TestBridge(t *testing.T) {
	ctx, s, token := start(t, relay.Config{})
	sc, err := sidecar.StartServer(sidecar.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	info := sc.Info()
	side, _, err := websocket.Dial(ctx, info.WSURL+"/ws/room/test", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + info.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer side.CloseNow()
	if _, _, err := side.Read(ctx); err != nil {
		t.Fatal(err)
	}
	a := join(t, ctx, s, "ABC123", token)
	b := join(t, ctx, s, "ABC123", token)
	recv(t, ctx, a, "join")
	bridgeCtx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- relay.Bridge(bridgeCtx, a, info.WSURL, info.Token, "test") }()
	_, welcome, err := side.Read(ctx)
	if err != nil || !strings.Contains(string(welcome), "vr_"+a.ID()) {
		t.Fatalf("bridge unavailable: %v, %s", err, welcome)
	}
	if err := side.Write(ctx, websocket.MessageText, []byte(`{"type":"msg","event":"note","data":"out"}`)); err != nil {
		t.Fatal(err)
	}
	f := recv(t, ctx, b, "msg")
	if f.Event != "note" || string(f.Data) != "\"out\"" {
		t.Fatalf("wrong outward message: %+v", f)
	}
	if err := b.Send(ctx, "note", json.RawMessage(`"in"`)); err != nil {
		t.Fatal(err)
	}
	_, raw, err := side.Read(ctx)
	if err != nil || !strings.Contains(string(raw), `"data":"in"`) {
		t.Fatalf("wrong return message: %v %s", err, raw)
	}
	stop()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("bridge did not terminate")
	}
}

func TestCloseDuringHandshake(t *testing.T) {
	for range 4 {
		ctx, s, token := start(t, relay.Config{})
		var wg sync.WaitGroup
		for range 10 {
			wg.Go(func() {
				c, err := relay.Join(ctx, s.URL(), "ABC123", token)
				if err == nil {
					c.Close()
				}
			})
		}
		wg.Go(func() { s.Close() })
		wg.Wait()
		waitStats(t, s, 0, 0)
	}
}

func TestTLSRoom(t *testing.T) {
	fixture := httptest.NewTLSServer(http.NotFoundHandler())
	cert := fixture.TLS.Certificates[0]
	leaf := fixture.Certificate()
	fixture.Close()
	key, err := x509.MarshalPKCS8PrivateKey(cert.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	crt, keyfile := filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	if err := os.WriteFile(crt, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyfile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, s, token := start(t, relay.Config{CertFile: crt, KeyFile: keyfile})
	if !strings.HasPrefix(s.URL(), "wss://127.0.0.1:") {
		t.Fatal("TLS not enabled")
	}
	roots := x509.NewCertPool()
	roots.AddCert(leaf)
	hc := &http.Client{Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots}}}
	defer hc.CloseIdleConnections()
	code := relay.NewCode()
	c, _, err := websocket.Dial(ctx, s.URL()+"/ws/room/"+code, &websocket.DialOptions{HTTPClient: hc, HTTPHeader: http.Header{"Authorization": {"Bearer " + relay.RoomToken(token, code)}}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	_, msg, err := c.Read(ctx)
	if err != nil || !strings.Contains(string(msg), code) {
		t.Fatalf("TLS room: %s, %v", msg, err)
	}
}
