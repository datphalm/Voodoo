package studio

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"voodoo/internal/graph"
)

//go:embed index.html studio.css studio.js labs.js drivers.js
var assets embed.FS

type Target struct {
	Drivers  []string `json:"drivers,omitempty"`
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Kind     string   `json:"kind"`
	PID      int      `json:"pid,omitempty"`
	Isolated bool     `json:"isolated,omitempty"`
}

type Branch struct {
	Name    string   `json:"name"`
	Parents []string `json:"parents,omitempty"`
	Current bool     `json:"current"`
}

type Mod struct {
	Driver       string   `json:"driver,omitempty"`
	Backend      string   `json:"backend,omitempty"`
	Instance     string   `json:"instance,omitempty"`
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Priority     int32    `json:"priority"`
	Capabilities []string `json:"capabilities,omitempty"`
}

type Backend struct {
	Targets    func(context.Context) ([]Target, error)
	Graph      func(context.Context, string) ([]graph.Node, error)
	Branches   func(context.Context, string) ([]Branch, error)
	Checkout   func(ctx context.Context, target, name string) error
	Mods       func(context.Context, string) ([]Mod, error)
	Undo       func(ctx context.Context, target, id string) error
	UndoDriver func(ctx context.Context, target, id, instance string) error
	Inspect    func(ctx context.Context, format string, data []byte) (any, error)
	Events     func(context.Context) (<-chan Event, error)
	Command    func(ctx context.Context, op, target string, payload json.RawMessage) (any, error)
}

type Server struct {
	URL   string `json:"url"`
	Token string `json:"-"`

	backend      Backend
	ctx          context.Context
	cancel       context.CancelFunc
	done         chan struct{}
	err          error
	mu           sync.Mutex
	handlers     sync.WaitGroup
	tickets      map[string]time.Time
	clients      map[chan []byte]context.CancelFunc
	history      [][]byte
	historyBytes int
	sequence     uint64
	inspectors   chan struct{}
}

func secret() string {
	var buf [32]byte
	rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

func Start(ctx context.Context, port int, b Backend) (*Server, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if b.Targets == nil || b.Graph == nil || b.Branches == nil || b.Checkout == nil || b.Mods == nil || b.Undo == nil || b.Inspect == nil {
		return nil, errors.New("studio: incomplete backend")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	var events <-chan Event
	if b.Events != nil {
		events, err = b.Events(ctx)
		if err != nil {
			cancel()
			ln.Close()
			return nil, err
		}
	}
	s := &Server{
		URL: "http://" + ln.Addr().String(), Token: secret(), backend: b,
		ctx: ctx, cancel: cancel, done: make(chan struct{}),
		clients: make(map[chan []byte]context.CancelFunc), tickets: make(map[string]time.Time),
		inspectors: make(chan struct{}, 2),
	}
	srv := &http.Server{
		Handler: http.HandlerFunc(s.serve), BaseContext: func(net.Listener) context.Context { return ctx },
		MaxHeaderBytes: 16 << 10, ReadHeaderTimeout: 3 * time.Second, ReadTimeout: 15 * time.Second,
		WriteTimeout: 25 * time.Second, IdleTimeout: 30 * time.Second,
	}
	serving := make(chan struct{})
	go func() {
		if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
			s.err = err
		}
		close(serving)
		cancel()
	}()
	go func() {
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
			case e, ok := <-events:
				if !ok {
					events = nil
					continue
				}
				s.Publish(e)
			}
		}
		srv.Close()
		<-serving
		// Hijacked WebSockets outlive http.Server.Close. Pair with admission
		// under the same mutex before waiting for their writers to finish.
		s.mu.Lock()
		s.history = nil
		s.historyBytes = 0
		clear(s.tickets)
		s.mu.Unlock()
		s.handlers.Wait()
		close(s.done)
	}()
	return s, nil
}

func (s *Server) Done() <-chan struct{} { return s.done }

func (s *Server) Close() error {
	s.cancel()
	<-s.done
	return s.err
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self'; connect-src 'self' ws"+s.URL[4:]+"; base-uri 'none'; form-action 'none'; frame-ancestors 'none'; object-src 'none'; require-trusted-types-for 'script'; trusted-types 'none'")
	origins := r.Header.Values("Origin")
	if "http://"+r.Host != s.URL || r.URL.IsAbs() || len(origins) > 1 || len(origins) == 1 && origins[0] != s.URL {
		http.Error(w, "invalid origin", http.StatusForbidden)
		return
	}
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		http.Error(w, "studio is closing", http.StatusServiceUnavailable)
		return
	}
	s.handlers.Add(1)
	s.mu.Unlock()
	defer s.handlers.Done()
	if r.Method == http.MethodGet && r.URL.RawQuery == "" {
		switch r.URL.Path {
		case "/favicon.ico":
			// Browsers request this automatically, before the user signs in.
			w.WriteHeader(http.StatusNoContent)
			return
		case "/", "/studio.css", "/studio.js", "/labs.js", "/drivers.js":
			name := strings.TrimPrefix(r.URL.Path, "/")
			switch name {
			case "":
				name = "index.html"
				h.Set("Content-Type", "text/html; charset=utf-8")
			case "studio.css":
				h.Set("Content-Type", "text/css; charset=utf-8")
			case "studio.js", "labs.js", "drivers.js":
				h.Set("Content-Type", "text/javascript; charset=utf-8")
			}
			f, err := assets.Open(name)
			if err != nil {
				http.NotFound(w, r)
				return
			}
			defer f.Close()
			io.Copy(w, f)
			return
		}
	}
	ws := r.URL.Path == "/ws/events" && r.Method == http.MethodGet && r.URL.RawQuery == ""
	auth := r.Header.Values("Authorization")
	bearer := len(auth) == 1 && subtle.ConstantTimeCompare([]byte(auth[0]), []byte("Bearer "+s.Token)) == 1
	if !bearer && !(ws && len(auth) == 0 && s.consumeTicket(r)) {
		h.Set("WWW-Authenticate", `Bearer realm="voodoo studio"`)
		http.Error(w, "invalid studio token", http.StatusUnauthorized)
		return
	}
	if ws {
		s.stream(w, r)
		return
	}
	s.api(w, r)
}

func validID(id string) bool {
	return id != "" && len(id) <= 512 && utf8.ValidString(id) && strings.TrimSpace(id) == id && !strings.ContainsAny(id, "\r\n\x00")
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var out any
	var err error
	q, queryErr := url.ParseQuery(r.URL.RawQuery)
	if queryErr != nil || len(q) > 1 || (len(q) != 0 && !q.Has("target") && !q.Has("format")) {
		http.Error(w, "invalid query", http.StatusBadRequest)
		return
	}
	target := q.Get("target")
	switch r.Method + " " + r.URL.Path {
	case "GET /api/targets":
		out, err = s.backend.Targets(ctx)
	case "GET /api/graph", "GET /api/branches", "GET /api/mods":
		if !validID(target) || len(q["target"]) != 1 {
			http.Error(w, "invalid target", 400)
			return
		}
		switch r.URL.Path {
		case "/api/graph":
			out, err = s.backend.Graph(ctx, target)
		case "/api/branches":
			out, err = s.backend.Branches(ctx, target)
		case "/api/mods":
			out, err = s.backend.Mods(ctx, target)
		}
	case "POST /api/checkout", "POST /api/undo":
		var req struct {
			Target   string          `json:"target"`
			Name     string          `json:"name"`
			Instance json.RawMessage `json:"instance,omitempty"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
		decoder.DisallowUnknownFields()
		if r.Header.Get("Content-Type") != "application/json" || decoder.Decode(&req) != nil || decoder.Decode(new(any)) != io.EOF || !validID(req.Target) || !validID(req.Name) {
			http.Error(w, "expected target and name", 400)
			return
		}
		switch {
		case req.Instance != nil:
			var instance string
			if r.URL.Path != "/api/undo" || s.backend.UndoDriver == nil || json.Unmarshal(req.Instance, &instance) != nil || len(instance) != 32 || !validID(instance) {
				http.Error(w, "invalid driver installation", http.StatusBadRequest)
				return
			}
			err = s.backend.UndoDriver(ctx, req.Target, req.Name, instance)
		case r.URL.Path == "/api/undo":
			err = s.backend.Undo(ctx, req.Target, req.Name)
		default:
			err = s.backend.Checkout(ctx, req.Target, req.Name)
		}
		if err == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	case "POST /api/inspect":
		format := q.Get("format")
		if len(q["format"]) != 1 || (format != "wasm" && format != "protobuf" && format != "msgpack") {
			http.Error(w, "unsupported format", 400)
			return
		}
		select {
		case s.inspectors <- struct{}{}:
			defer func() { <-s.inspectors }()
		default:
			http.Error(w, "inspector is busy", http.StatusTooManyRequests)
			return
		}
		const maxInput = 10 << 20
		if r.ContentLength > maxInput {
			http.Error(w, "input exceeds 10 MiB", http.StatusRequestEntityTooLarge)
			return
		}
		data, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, maxInput))
		if readErr != nil {
			http.Error(w, "cannot read input (10 MiB limit)", 413)
			return
		}
		if len(data) == 0 {
			http.Error(w, "empty input", 400)
			return
		}
		out, err = s.backend.Inspect(ctx, format, data)
		if err != nil {
			http.Error(w, "could not decode input as "+format, 422)
			return
		}
	case "POST /api/blueprint/compile", "POST /api/blueprint/apply",
		"POST /api/trace/start", "POST /api/trace/snapshot", "POST /api/trace/stop", "POST /api/trace/wish",
		"POST /api/shader/install", "POST /api/shader/inspect", "POST /api/shader/patch", "POST /api/shader/undo",
		"POST /api/watch/status", "POST /api/uia/query", "POST /api/package/verify":
		if len(q["target"]) != 1 || !graph.ValidProviderID(strings.TrimSuffix(target, ":isolated")) || r.Header.Get("Content-Type") != "application/json" {
			http.Error(w, "expected a target and JSON payload", 400)
			return
		}
		data, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 256<<10))
		if readErr != nil {
			http.Error(w, "cannot read payload (256 KiB limit)", http.StatusRequestEntityTooLarge)
			return
		}
		data = bytes.TrimSpace(data)
		if len(data) == 0 || data[0] != '{' || !utf8.Valid(data) || !json.Valid(data) {
			http.Error(w, "expected one JSON object", 400)
			return
		}
		op := strings.Replace(strings.TrimPrefix(r.URL.Path, "/api/"), "/", ".", 1)
		if strings.HasPrefix(op, "blueprint.") {
			manifest, compileErr := compileBlueprint(data, target)
			if compileErr != nil {
				msg := compileErr.Error()
				if len(msg) > 256 || strings.Contains(msg, s.Token) {
					msg = "invalid blueprint"
				}
				http.Error(w, msg, http.StatusUnprocessableEntity)
				return
			}
			if op == "blueprint.compile" {
				out = map[string]string{"manifest": string(manifest)}
				break
			}
		}
		if s.backend.Command == nil {
			http.Error(w, "Studio command unavailable", http.StatusServiceUnavailable)
			return
		}
		out, err = s.backend.Command(ctx, op, target, data)
		if err == nil {
			switch op {
			case "blueprint.apply", "trace.start", "trace.stop", "shader.install", "shader.patch", "shader.undo":
				s.Publish(Event{Kind: "studio", Target: target, Name: op})
			}
		}
	case "POST /api/ticket":
		s.ticket(w)
		return
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		http.Error(w, "target request failed", http.StatusBadGateway)
		return
	}
	data, err := json.Marshal(out)
	if err != nil || len(data) > 16<<20 || bytes.Contains(data, []byte(s.Token)) {
		http.Error(w, "invalid or oversized response", http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Write(data)
}
