package relay

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

const MaxFrameBytes = 64 << 10
const codeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"

type Config struct {
	Addr, Token, CertFile, KeyFile string
	IdleTimeout                    time.Duration
	MaxRooms, MaxPeers, Rate       int
}

type Stats struct {
	Rooms int `json:"rooms"`
	Peers int `json:"peers"`
}

type Frame struct {
	Type   string          `json:"type"`
	Room   string          `json:"room,omitempty"`
	PeerID string          `json:"peerId,omitempty"`
	Peers  []string        `json:"peers,omitempty"`
	From   string          `json:"from,omitempty"`
	To     string          `json:"to,omitempty"`
	Event  string          `json:"event,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

type Server struct {
	cfg       Config
	url       string
	host      string
	cert      *x509.Certificate
	http      *http.Server
	ctx       context.Context
	stop      context.CancelFunc
	closeOnce sync.Once
	mu        sync.Mutex
	rooms     map[string]*room
	attempts  map[string]*bucket
	active    int
	wg        sync.WaitGroup
}

type room struct {
	active time.Time
	peers  map[string]*peer
}

type peer struct {
	id     string
	cancel context.CancelFunc
	out    chan []byte
}

type bucket struct {
	last    time.Time
	credits float64
}

func (b *bucket) allow(now time.Time, rate int) bool {
	b.credits = min(float64(rate), b.credits+now.Sub(b.last).Seconds()*float64(rate))
	b.last = now
	if b.credits < 1 {
		return false
	}
	b.credits--
	return true
}

func NewCode() string {
	var b [6]byte
	rand.Read(b[:])
	for i, v := range b {
		b[i] = codeAlphabet[v&31]
	}
	return string(b[:])
}

func validCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for _, v := range code {
		if !(v >= 'A' && v <= 'Z' || v >= '0' && v <= '9') {
			return false
		}
	}
	return true
}

// A captured bearer authorizes one room only. The server secret stays off the wire.
func RoomToken(secret, code string) string {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte("voodoo.room.v1/" + code))
	return "v1." + base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func Listen(cfg Config) (*Server, error) {
	if cfg.Addr == "" {
		cfg.Addr = "127.0.0.1:0"
	}
	host, _, err := net.SplitHostPort(cfg.Addr)
	addr := net.ParseIP(host)
	if err != nil || addr == nil {
		return nil, errors.New("relay address must be numeric IP:port")
	}
	if len(cfg.Token) < 32 || len(cfg.Token) > 4096 || strings.HasPrefix(cfg.Token, "v1.") {
		return nil, errors.New("relay requires a server secret of 32–4096 bytes")
	}
	if cfg.IdleTimeout == 0 {
		cfg.IdleTimeout = 5 * time.Minute
	}
	if cfg.MaxRooms == 0 {
		cfg.MaxRooms = 64
	}
	if cfg.MaxPeers == 0 {
		cfg.MaxPeers = 32
	}
	if cfg.Rate == 0 {
		cfg.Rate = 120
	}
	if cfg.IdleTimeout < 50*time.Millisecond || cfg.MaxRooms < 1 || cfg.MaxRooms > 1024 || cfg.MaxPeers < 1 || cfg.MaxPeers > 256 || cfg.Rate < 1 || cfg.Rate > 1000 {
		return nil, errors.New("invalid relay limits")
	}
	s := &Server{cfg: cfg, rooms: make(map[string]*room), attempts: make(map[string]*bucket)}
	scheme := "ws"
	var tlsConfig *tls.Config
	if cfg.CertFile != "" || cfg.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.CertFile, cfg.KeyFile)
		if err != nil {
			return nil, err
		}
		s.cert, err = x509.ParseCertificate(cert.Certificate[0])
		if err != nil {
			return nil, err
		}
		tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
		scheme = "wss"
	} else if !addr.IsLoopback() {
		return nil, errors.New("off-host relay requires a TLS certificate and key")
	}
	ln, err := net.Listen("tcp", cfg.Addr)
	if err != nil {
		return nil, err
	}
	if tlsConfig != nil {
		ln = tls.NewListener(ln, tlsConfig)
	}
	s.host = ln.Addr().String()
	s.url = scheme + "://" + s.host
	s.ctx, s.stop = context.WithCancel(context.Background())
	s.http = &http.Server{Handler: http.HandlerFunc(s.serve), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second, IdleTimeout: 10 * time.Second, MaxHeaderBytes: 8192}
	s.wg.Go(func() { _ = s.http.Serve(ln); s.stop() })
	s.wg.Go(s.evict)
	return s, nil
}

func (s *Server) URL() string { return s.url }

func (s *Server) Stats() Stats {
	s.mu.Lock()
	defer s.mu.Unlock()
	stats := Stats{Rooms: len(s.rooms)}
	for _, r := range s.rooms {
		stats.Peers += len(r.peers)
	}
	return stats
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.mu.Lock()
		s.stop()
		s.mu.Unlock()
		s.http.Close()
		s.wg.Wait()
	})
	return nil
}

func (s *Server) evict() {
	ticker := time.NewTicker(min(30*time.Second, s.cfg.IdleTimeout/2))
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case now := <-ticker.C:
			s.mu.Lock()
			for code, r := range s.rooms {
				if now.Sub(r.active) < s.cfg.IdleTimeout {
					continue
				}
				delete(s.rooms, code)
				for _, p := range r.peers {
					p.cancel()
				}
			}
			for ip, b := range s.attempts {
				if now.Sub(b.last) > time.Minute {
					delete(s.attempts, ip)
				}
			}
			s.mu.Unlock()
		}
	}
}

func (s *Server) hostOK(host string) bool {
	if s.cert == nil {
		return host == s.host
	}
	name, port, err := net.SplitHostPort(host)
	if err != nil {
		name, port = host, "443"
	}
	_, bound, _ := net.SplitHostPort(s.host)
	return port == bound && s.cert.VerifyHostname(name) == nil
}

func (s *Server) admit(ip string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil || s.active >= min(1024, s.cfg.MaxRooms*s.cfg.MaxPeers) {
		return false
	}
	b := s.attempts[ip]
	if b == nil {
		if len(s.attempts) >= 4096 {
			return false
		}
		b = &bucket{}
		s.attempts[ip] = b
	}
	if !b.allow(time.Now(), 32) {
		return false
	}
	// Hijacked sockets outlive net/http shutdown. Count upgrades before Accept.
	s.active++
	s.wg.Add(1)
	return true
}

func (s *Server) serve(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	code, found := strings.CutPrefix(req.URL.Path, "/ws/room/")
	if req.Method != "GET" || req.ContentLength != 0 || len(req.TransferEncoding) != 0 || !found || !validCode(code) || req.URL.RawPath != "" || req.URL.RawQuery != "" || req.URL.ForceQuery || req.URL.IsAbs() {
		http.NotFound(w, req)
		return
	}
	// The relay is for native clients. Browser mods reach it via the local Sidecar.
	if !s.hostOK(req.Host) || len(req.Header.Values("Origin")) > 0 || len(req.Header.Values("Sec-Fetch-Site")) > 0 || len(req.Header.Values("Sec-Fetch-Mode")) > 0 {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	ip, _, _ := net.SplitHostPort(req.RemoteAddr)
	if !s.admit(ip) {
		http.Error(w, "relay limit reached", http.StatusTooManyRequests)
		return
	}
	defer func() { s.mu.Lock(); s.active--; s.mu.Unlock(); s.wg.Done() }()
	auth := req.Header.Values("Authorization")
	if len(auth) != 1 || !hmac.Equal([]byte(auth[0]), []byte("Bearer "+RoomToken(s.cfg.Token, code))) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	// Control frames are consumed inside Read and otherwise evade the
	// message budget. Both callbacks run synchronously on the sole reader.
	var controls bucket
	allowControl := func(context.Context, []byte) bool {
		if !controls.allow(time.Now(), max(10, s.cfg.Rate)) {
			cancel()
			return false
		}
		return true
	}
	c, err := websocket.Accept(w, req, &websocket.AcceptOptions{
		OnPingReceived: allowControl,
		OnPongReceived: func(ctx context.Context, b []byte) { allowControl(ctx, b) },
	})
	if err != nil {
		return
	}
	defer c.CloseNow()
	c.SetReadLimit(MaxFrameBytes)
	p := &peer{id: rand.Text(), cancel: cancel, out: make(chan []byte, 16)}
	r := s.join(code, p)
	if r == nil {
		return
	}
	defer s.leave(code, r, p)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer cancel()
		for {
			select {
			case <-ctx.Done():
				return
			case msg := <-p.out:
				if write(ctx, c, msg) != nil {
					return
				}
			}
		}
	}()
	var budget bucket
	for {
		typ, data, err := c.Read(ctx)
		if err != nil || typ != websocket.MessageText || !budget.allow(time.Now(), s.cfg.Rate) || !utf8.Valid(data) {
			break
		}
		var msg struct {
			Type  string          `json:"type"`
			Event string          `json:"event"`
			To    string          `json:"to"`
			Data  json.RawMessage `json:"data"`
		}
		if json.Unmarshal(data, &msg) != nil || msg.Type != "msg" || len(msg.Event) > 64 || msg.To != "" && !validPeer(msg.To) || len(msg.Data) == 0 {
			break
		}
		frame := Frame{Type: "msg", Room: code, From: p.id, To: msg.To, Event: msg.Event, Data: msg.Data}
		b, err := json.Marshal(frame)
		if err != nil || len(b) > MaxFrameBytes {
			break
		}
		s.mu.Lock()
		if s.rooms[code] != r || ctx.Err() != nil {
			s.mu.Unlock()
			break
		}
		r.active = time.Now()
		r.broadcast(p, msg.To, b)
		s.mu.Unlock()
	}
	cancel()
	<-done
}

func (s *Server) join(code string, p *peer) *room {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return nil
	}
	r := s.rooms[code]
	if r == nil {
		if len(s.rooms) >= s.cfg.MaxRooms {
			return nil
		}
		r = &room{peers: make(map[string]*peer)}
		s.rooms[code] = r
	}
	if len(r.peers) >= s.cfg.MaxPeers {
		return nil
	}
	r.active = time.Now()
	ids := make([]string, 0, len(r.peers))
	for id := range r.peers {
		ids = append(ids, id)
	}
	welcome, _ := json.Marshal(Frame{Type: "welcome", Room: code, PeerID: p.id, Peers: ids})
	p.out <- welcome
	joined, _ := json.Marshal(Frame{Type: "join", Room: code, PeerID: p.id})
	r.broadcast(p, "", joined)
	r.peers[p.id] = p
	return r
}

func (s *Server) leave(code string, r *room, p *peer) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.rooms[code] != r {
		return
	}
	delete(r.peers, p.id)
	if len(r.peers) == 0 {
		delete(s.rooms, code)
		return
	}
	left, _ := json.Marshal(Frame{Type: "leave", Room: code, PeerID: p.id})
	r.broadcast(p, "", left)
}

func (r *room) broadcast(from *peer, to string, b []byte) {
	for id, p := range r.peers {
		if p == from || to != "" && id != to {
			continue
		}
		select {
		case p.out <- b:
		default:
			p.cancel()
		}
	}
}

func write(ctx context.Context, c *websocket.Conn, msg []byte) error {
	if len(msg) > MaxFrameBytes {
		return fmt.Errorf("relay frame exceeds %d bytes", MaxFrameBytes)
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.Write(ctx, websocket.MessageText, msg)
}
