package replay

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

type route struct{ method, path string }
type match struct {
	route
	query, body string
}
type sequence struct {
	responses []Exchange
	next      atomic.Uint64
	delay     time.Duration
}

type Server struct {
	URL      string
	cancel   context.CancelFunc
	done     chan struct{}
	err      error
	routes   map[match]*sequence
	mu       sync.Mutex
	stopping bool
	handlers sync.WaitGroup
	slots    chan struct{}
}

func prepare(tape Tape, rules []Rule) (map[match]*sequence, error) {
	if err := tape.check(); err != nil {
		return nil, err
	}
	if len(rules) > maxExchanges {
		return nil, errors.New("too many replay rules")
	}
	overrides := make(map[route]Rule, len(rules))
	for _, r := range rules {
		if r.Method == "" {
			r.Method = "GET"
		}
		if err := checkRoute(r.Method, r.Path); err != nil {
			return nil, err
		}
		if r.LatencyMS < 0 || r.LatencyMS > 30000 {
			return nil, errors.New("rule latency must be 0–30000 ms")
		}
		k := route{r.Method, r.Path}
		if _, exists := overrides[k]; exists {
			return nil, errors.New("duplicate replay rule")
		}
		overrides[k] = r
	}
	patched := Tape{Exchanges: slices.Clone(tape.Exchanges)}
	seen := make(map[route]bool)
	for i := range patched.Exchanges {
		e := &patched.Exchanges[i]
		if e.Method == "" {
			e.Method = "GET"
		}
		k := route{e.Method, e.Path}
		if r, ok := overrides[k]; ok {
			seen[k] = true
			if r.Status != 0 {
				e.Status = r.Status
			}
			if r.ContentType != "" {
				e.ContentType = r.ContentType
			}
			if r.Body != nil {
				e.Body = r.Body
				e.ContentEncoding = ""
			}
			if r.Frames != nil {
				e.Frames = r.Frames
			}
		}
	}
	if len(seen) != len(overrides) {
		return nil, errors.New("replay rule has no recorded route")
	}
	if err := patched.check(); err != nil {
		return nil, err
	}
	routes := make(map[match]*sequence)
	for _, e := range patched.Exchanges {
		e.Body = bytes.Clone(e.Body)
		e.Frames = slices.Clone(e.Frames)
		for i, f := range e.Frames {
			e.Frames[i].Data = bytes.Clone(f.Data)
		}
		key := match{route{e.Method, e.Path}, strings.ToLower(e.QueryHash), strings.ToLower(e.BodyHash)}
		seq := routes[key]
		if seq == nil {
			seq = &sequence{delay: time.Duration(overrides[key.route].LatencyMS) * time.Millisecond}
			routes[key] = seq
		}
		seq.responses = append(seq.responses, e)
	}
	return routes, nil
}

func Start(parent context.Context, tape Tape, rules []Rule, port int) (*Server, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	routes, err := prepare(tape, rules)
	if err != nil {
		return nil, err
	}
	if port < 0 || port > 65535 {
		return nil, errors.New("invalid replay port")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Server{URL: "http://" + ln.Addr().String(), cancel: cancel, done: make(chan struct{}), routes: routes, slots: make(chan struct{}, 16)}
	srv := &http.Server{
		Handler:           http.HandlerFunc(s.serve),
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 45 * time.Second, IdleTimeout: 15 * time.Second, MaxHeaderBytes: 16 << 10,
		BaseContext: func(net.Listener) context.Context { return ctx },
	}
	go func() {
		stop := context.AfterFunc(ctx, func() { _ = srv.Close() })
		err := srv.Serve(ln)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			s.err = err
		}
		stop()
		cancel()
		s.mu.Lock()
		s.stopping = true
		s.mu.Unlock()
		_ = srv.Close()
		// http.Server.Close does not join hijacked WebSocket handlers.
		s.handlers.Wait()
		close(s.done)
	}()
	return s, nil
}

func (s *Server) Close() error {
	s.cancel()
	<-s.done
	return s.err
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	origins := r.Header.Values("Origin")
	if "http://"+r.Host != s.URL || len(origins) > 1 || len(origins) == 1 && origins[0] != s.URL {
		http.Error(w, "invalid replay origin", http.StatusForbidden)
		return
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" && site != "none" {
		http.Error(w, "cross-site request", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	if s.stopping {
		s.mu.Unlock()
		return
	}
	s.handlers.Add(1)
	s.mu.Unlock()
	defer s.handlers.Done()
	select {
	case s.slots <- struct{}{}:
		defer func() { <-s.slots }()
	default:
		http.Error(w, "busy", http.StatusServiceUnavailable)
		return
	}
	key := match{route: route{r.Method, r.URL.EscapedPath()}}
	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		key.method = "WS"
	}
	if r.URL.RawQuery != "" {
		key.query = digest([]byte(r.URL.RawQuery))
	}
	if r.ContentLength != 0 {
		h := sha256.New()
		n, err := io.Copy(h, http.MaxBytesReader(w, r.Body, maxBody))
		if err != nil {
			http.Error(w, "invalid request body", http.StatusRequestEntityTooLarge)
			return
		}
		if n > 0 {
			key.body = hex.EncodeToString(h.Sum(nil))
		}
	}
	seq := s.routes[key]
	if seq == nil {
		http.NotFound(w, r)
		return
	}
	ex := seq.responses[(seq.next.Add(1)-1)%uint64(len(seq.responses))]
	if seq.delay > 0 {
		select {
		case <-r.Context().Done():
			return
		case <-time.After(seq.delay):
		}
	}
	if key.method == "WS" {
		play(w, r, ex.Frames)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if ex.ContentType != "" {
		w.Header().Set("Content-Type", ex.ContentType)
	}
	if ex.ContentEncoding != "" {
		w.Header().Set("Content-Encoding", ex.ContentEncoding)
	}
	if ex.Status != 0 {
		w.WriteHeader(ex.Status)
	}
	_, _ = w.Write(ex.Body)
}

func play(w http.ResponseWriter, r *http.Request, frames []Frame) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionNoContextTakeover})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxBody)
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	for _, f := range frames {
		if !f.Send {
			if err := conn.Write(ctx, websocket.MessageType(f.Opcode), f.Data); err != nil {
				return
			}
			continue
		}
		op, b, err := conn.Read(ctx)
		if err != nil {
			return
		}
		if int(op) != f.Opcode || f.Hash != "" && !strings.EqualFold(digest(b), f.Hash) || f.Hash == "" && !bytes.Equal(b, f.Data) {
			return
		}
	}
}
