package expose

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/runtime"
)

//go:embed openapi.json
var openAPI []byte

const (
	maxBody    = 64 << 10
	maxReply   = 2 << 20
	maxEffects = 4096
)

type Config struct {
	Graph     graph.GraphProvider `json:"-"`
	Spec      runtime.ExposeSpec
	Token     string                                                                `json:"-"`
	Publish   func(context.Context, string, json.RawMessage) error                  `json:"-"`
	Subscribe func(context.Context, graph.Subscription) (<-chan graph.Event, error) `json:"-"`
}

// The caller owns Graph. Each gateway owns its subscriptions and mutations.
type Server struct {
	cfg    Config
	host   string
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}
	err    error

	handlers sync.RWMutex
	streams  chan struct{}
	requests chan struct{}
	change   sync.Mutex
	undo     []string
}

func Start(parent context.Context, cfg Config) (*Server, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if cfg.Graph == nil {
		return nil, errors.New("expose requires a graph provider")
	}
	if cfg.Subscribe == nil {
		cfg.Subscribe = cfg.Graph.Subscribe
	}
	if cfg.Token == "" {
		cfg.Token = rand.Text()
	}
	if len(cfg.Token) < 24 || len(cfg.Token) > 256 || strings.ContainsFunc(cfg.Token, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("-._~+/=", r))
	}) {
		return nil, errors.New("invalid bearer token")
	}
	for _, list := range []*[]string{&cfg.Spec.Origins, &cfg.Spec.Selectors, &cfg.Spec.Actions, &cfg.Spec.Topics} {
		if len(*list) > 64 {
			return nil, errors.New("too many expose filters")
		}
		*list = slices.Clone(*list)
		for _, s := range *list {
			if s == "" || s != strings.TrimSpace(s) || len(s) > 1024 || strings.ContainsAny(s, "\x00\r\n") {
				return nil, errors.New("invalid expose filter")
			}
		}
	}
	for _, o := range cfg.Spec.Origins {
		u, err := url.Parse(o)
		if err != nil || u.Scheme != "http" && u.Scheme != "https" || u.Hostname() == "" || strings.ContainsAny(o, "*%\\") || strings.HasSuffix(o, ":") || o != u.Scheme+"://"+u.Host {
			return nil, errors.New("expected exact HTTP(S) origin")
		}
		if port := u.Port(); port != "" {
			if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
				return nil, errors.New("invalid origin port")
			}
		}
	}
	ln, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", cfg.Spec.Port))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	s := &Server{
		cfg: cfg, ctx: ctx, cancel: cancel, host: ln.Addr().String(),
		done: make(chan struct{}), streams: make(chan struct{}, 32), requests: make(chan struct{}, 64),
	}
	srv := &http.Server{
		Handler: s, BaseContext: func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 10 * time.Second,
		IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10,
	}
	closed := make(chan struct{})
	context.AfterFunc(ctx, func() { _ = srv.Close(); close(closed) })
	go func() {
		defer close(s.done)
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.err = err
		}
		cancel()
		<-closed
		// HTTP shutdown does not wait for hijacked WebSockets. Pair this
		// barrier with admission in ServeHTTP before rolling back the journal.
		s.handlers.Lock()
		s.handlers.Unlock()
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, id := range slices.Backward(s.undo) {
			if err := cfg.Graph.Rollback(cleanup, id); err != nil {
				s.err = errors.Join(s.err, err)
			}
		}
	}()
	return s, nil
}

func (s *Server) URL() string           { return "http://" + s.host }
func (s *Server) Token() string         { return s.cfg.Token }
func (s *Server) Done() <-chan struct{} { return s.done }
func (s *Server) Close() error          { s.cancel(); <-s.done; return s.err }

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.handlers.RLock()
	defer s.handlers.RUnlock()
	if s.ctx.Err() != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	select {
	case s.requests <- struct{}{}:
		defer func() { <-s.requests }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}

	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Vary", "Origin")
	if r.Host != s.host || r.URL.IsAbs() || r.URL.RawPath != "" || r.URL.RawQuery != "" && r.URL.Path != "/graph" {
		http.Error(w, "invalid request authority or path", http.StatusForbidden)
		return
	}
	origin := r.Header.Get("Origin")
	if len(r.Header.Values("Origin")) > 0 {
		if len(r.Header.Values("Origin")) != 1 || origin != s.URL() && !slices.Contains(s.cfg.Spec.Origins, origin) {
			http.Error(w, "origin denied", http.StatusForbidden)
			return
		}
		h.Set("Access-Control-Allow-Origin", origin)
	}
	method := http.MethodPost
	switch r.URL.Path {
	case "/graph", "/events", "/openapi.json":
		method = http.MethodGet
	case "/graph/query", "/state/read", "/state/write", "/actions/invoke", "/bus/publish":
	default:
		http.NotFound(w, r)
		return
	}
	if r.Method == http.MethodOptions {
		if origin == "" || r.Header.Get("Access-Control-Request-Method") != method {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		for _, line := range r.Header.Values("Access-Control-Request-Headers") {
			for key := range strings.SplitSeq(line, ",") {
				switch strings.ToLower(strings.TrimSpace(key)) {
				case "content-type", "authorization":
				default:
					w.WriteHeader(http.StatusForbidden)
					return
				}
			}
		}
		h.Set("Access-Control-Allow-Methods", method)
		h.Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.cfg.Token)) != 1 {
		h.Set("WWW-Authenticate", `Bearer realm="voodoo"`)
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return
	}
	if r.Method != method {
		h.Set("Allow", method)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == "/events" {
		s.events(w, r)
		return
	}
	if r.URL.Path == "/openapi.json" {
		h.Set("Content-Type", "application/json")
		_, _ = w.Write(openAPI)
		return
	}
	if r.Method == http.MethodPost {
		media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if err != nil || media != "application/json" {
			w.WriteHeader(http.StatusUnsupportedMediaType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	result, err := s.call(ctx, r)
	if err != nil {
		status := http.StatusBadGateway
		var large *http.MaxBytesError
		switch {
		case errors.As(err, &large):
			status = http.StatusRequestEntityTooLarge
		case errors.Is(err, errInvalid):
			status = http.StatusBadRequest
		case errors.Is(err, errDenied):
			status = http.StatusForbidden
		case errors.Is(err, errFull):
			status = http.StatusTooManyRequests
		case errors.Is(err, context.DeadlineExceeded):
			status = http.StatusGatewayTimeout
		}
		http.Error(w, http.StatusText(status), status)
		return
	}
	body, err := json.Marshal(result)
	if err != nil || len(body) > maxReply {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	h.Set("Content-Type", "application/json")
	_, _ = w.Write(body)
}

var (
	errInvalid = errors.New("invalid request")
	errDenied  = errors.New("not projected")
	errFull    = errors.New("mutation journal full")
)

func decode(r *http.Request, dst any) error {
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return errors.Join(errInvalid, err)
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.Join(errInvalid, err)
	}
	return nil
}
