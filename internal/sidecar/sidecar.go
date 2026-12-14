package sidecar

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/journal"
	"voodoo/internal/target"
)

const (
	DefaultPort   = 17890
	infoFile      = "sidecar.json"
	wsMaxDrops    = 256
	wsReadLimit   = 1 << 20
	wsWritePeriod = 2 * time.Second
)

var probeHTTP = &http.Client{Timeout: 250 * time.Millisecond, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

type Info struct {
	ControlToken string    `json:"controlToken,omitempty"`
	PID          int       `json:"pid"`
	Addr         string    `json:"addr"`
	Port         int       `json:"port"`
	URL          string    `json:"url"`
	WSURL        string    `json:"wsUrl"`
	Token        string    `json:"token"`
	StartedAt    time.Time `json:"startedAt"`
}

type Status struct {
	Running   bool           `json:"running"`
	Reused    bool           `json:"reused,omitempty"`
	PID       int            `json:"pid,omitempty"`
	Addr      string         `json:"addr,omitempty"`
	Port      int            `json:"port,omitempty"`
	URL       string         `json:"url,omitempty"`
	WSURL     string         `json:"wsUrl,omitempty"`
	UptimeMs  int64          `json:"uptimeMs,omitempty"`
	Rooms     int            `json:"rooms"`
	RoomPeers int            `json:"roomPeers"`
	BusPeers  int            `json:"busPeers"`
	BusTopics int            `json:"busTopics"`
	RoomList  map[string]int `json:"roomList,omitempty"`
}

type Config struct {
	Control func(*Server) Control
	Port    int
	DataDir string
	Token   string
}

type Server struct {
	control     Control
	info        Info
	ln          net.Listener
	httpSrv     *http.Server
	baseCancel  context.CancelFunc
	rooms       *roomHub
	bus         *busHub
	states      *stateStore
	relayClient *http.Client
	sockets     sync.RWMutex
	closeErr    error
	closeOnce   sync.Once
	stopCh      chan struct{}
}

func StartServer(cfg Config) (*Server, error) {
	dataDir := cfg.DataDir
	if dataDir == "" {
		dataDir = target.DataDir()
	}
	token := cfg.Token
	if token == "" {
		if token = randHex(32); token == "" {
			return nil, errors.New("failed to generate sidecar capability token")
		}
	}

	ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(cfg.Port)))
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))

	baseCtx, baseCancel := context.WithCancel(context.Background())
	s := &Server{
		info: Info{
			PID:       os.Getpid(),
			Addr:      addr,
			Port:      port,
			URL:       "http://" + addr,
			WSURL:     "ws://" + addr,
			Token:     token,
			StartedAt: time.Now().UTC(),
		},
		ln:          ln,
		baseCancel:  baseCancel,
		states:      &stateStore{root: filepath.Join(dataDir, "states")},
		relayClient: newRelayClient(port),
		stopCh:      make(chan struct{}),
	}
	s.rooms = &roomHub{baseCtx: baseCtx, rooms: make(map[string]*room)}
	s.bus = &busHub{baseCtx: baseCtx, peers: make(map[string]*busPeer)}

	if cfg.Control != nil {
		s.info.ControlToken = randHex(32)
		if s.info.ControlToken == "" {
			baseCancel()
			ln.Close()
			return nil, errors.New("control token generation failed")
		}
		s.control = cfg.Control(s)
		s.bus.event = s.control.Event
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.Status()) })

	// HTTP shutdown does not wait for hijacked connections.
	socket := func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			s.sockets.RLock()
			defer s.sockets.RUnlock()
			if baseCtx.Err() == nil {
				next(w, r)
			}
		}
	}
	mux.HandleFunc("GET /ws/room/{room}", socket(s.rooms.handleWS))
	mux.HandleFunc("GET /ws/bus", socket(s.bus.handleWS))
	mux.HandleFunc("POST /api/bus", s.bus.handleHTTPPublish)
	mux.HandleFunc("GET /api/state/{app}", s.states.handleListApp)
	mux.HandleFunc("GET /api/state/{app}/{slot}", s.states.handleGet)
	mux.HandleFunc("PUT /api/state/{app}/{slot}", s.states.handleSave)
	mux.HandleFunc("POST /api/state/{app}/{slot}", s.states.handleSave)
	mux.HandleFunc("POST /api/state/{app}/{slot}/branch", s.states.handleBranch)
	mux.HandleFunc("DELETE /api/state/{app}/{slot}", s.states.handleDelete)
	mux.HandleFunc("POST /api/relay", s.handleRelay)
	mux.HandleFunc("GET /api/sandbox/time", sandboxTime)

	routes := http.NewServeMux()
	routes.HandleFunc("/api/control", s.controlRequest)
	if cfg.Control != nil {
		routes.HandleFunc("POST /api/stop", func(w http.ResponseWriter, r *http.Request) {
			if !s.authorizedControl(r) {
				writeError(w, http.StatusUnauthorized, "unauthorized")
				return
			}
			s.handleStop(w, r)
		})
	} else {
		mux.HandleFunc("POST /api/stop", s.handleStop)
	}
	routes.Handle("/", s.withAuthAndCORS(mux))
	s.httpSrv = &http.Server{ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second, IdleTimeout: 30 * time.Second, Handler: routes}
	go func() { _ = s.httpSrv.Serve(s.ln) }()
	return s, nil
}

func (s *Server) Info() Info { return s.info }

func (s *Server) Done() <-chan struct{} { return s.stopCh }

func (s *Server) Status() Status {
	rooms, roomPeers, roomList := s.rooms.stats()
	busPeers, busTopics := s.bus.stats()
	return Status{
		Running:   true,
		PID:       s.info.PID,
		Addr:      s.info.Addr,
		Port:      s.info.Port,
		URL:       s.info.URL,
		WSURL:     s.info.WSURL,
		UptimeMs:  time.Since(s.info.StartedAt).Milliseconds(),
		Rooms:     rooms,
		RoomPeers: roomPeers,
		BusPeers:  busPeers,
		BusTopics: busTopics,
		RoomList:  roomList,
	}
}

func (s *Server) Close() error {
	s.closeOnce.Do(func() {
		s.baseCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		s.closeErr = s.httpSrv.Shutdown(ctx)
		cancel()
		_ = s.httpSrv.Close()
		_ = s.ln.Close()
		s.relayClient.CloseIdleConnections()
		s.sockets.Lock()
		s.sockets.Unlock()
		if s.control.Close != nil {
			s.closeErr = errors.Join(s.closeErr, s.control.Close())
		}
		close(s.stopCh)
	})
	return s.closeErr
}

func (s *Server) withAuthAndCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
		h.Set("Access-Control-Allow-Headers", "Authorization, X-Voodoo-Token, Content-Type")
		// Required by Chromium Private Network Access when https:// pages call http://127.0.0.1.
		h.Set("Access-Control-Allow-Private-Network", "true")
		h.Set("Access-Control-Max-Age", "86400")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		tok := extractToken(r)
		if len(tok) != len(s.info.Token) || subtle.ConstantTimeCompare([]byte(tok), []byte(s.info.Token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func extractToken(r *http.Request) string {
	if tok := strings.TrimSpace(r.Header.Get("X-Voodoo-Token")); tok != "" {
		return tok
	}
	if auth := r.Header.Get("Authorization"); len(auth) > 7 && strings.EqualFold(auth[:7], "Bearer ") {
		return strings.TrimSpace(auth[7:])
	}
	return r.URL.Query().Get("token")
}

func (s *Server) handleStop(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"stopped": true})
	if fl, ok := w.(http.Flusher); ok {
		fl.Flush()
	}
	go func() { _ = s.Close() }()
}

func Active(ctx context.Context) (*Info, *Status) {
	dataDir := target.DataDir()
	info, ok := loadInfo(dataDir)
	if !ok {
		return nil, nil
	}
	st, err := probeStatus(ctx, info)
	if err != nil {
		// Cancellation or a busy listener is not proof that the owner exited.
		if ctx.Err() == nil && connectionRefused(err) {
			if lock, lockErr := claim(filepath.Join(dataDir, ".sidecar.lock")); lockErr == nil {
				removeInfoIfMatches(dataDir, info.PID, info.Token)
				lock.Close()
			}
		}
		return nil, nil
	}
	return &info, st
}

func Ensure(ctx context.Context, port int) (*Info, *Status, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if info, st := Active(ctx); info != nil {
		if port > 0 && info.Port != port {
			return nil, nil, fmt.Errorf("sidecar already running on %s (requested port %d)", info.Addr, port)
		}
		st.Reused = true
		return info, st, nil
	}

	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, nil, err
	}
	args := []string{"sidecar", "start", "--foreground"}
	if port > 0 {
		args = append(args, "--port", strconv.Itoa(port))
	}
	if _, err := spawnDetachedSidecar(exe, args); err != nil {
		return nil, nil, fmt.Errorf("spawn detached sidecar: %w", err)
	}

	for deadline := time.Now().Add(2500 * time.Millisecond); time.Now().Before(deadline); {
		if info, st := Active(ctx); info != nil {
			if port > 0 && info.Port != port {
				return nil, nil, fmt.Errorf("sidecar already running on %s (requested port %d)", info.Addr, port)
			}
			return info, st, nil
		}
		select {
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
	return nil, nil, errors.New("timed out waiting for detached sidecar startup")
}

// Hold the startup lock for the whole recovery. A failed status probe
// alone cannot distinguish a crashed Sidecar from a busy one.
func LockStopped() (*os.File, error) {
	f, err := claim(filepath.Join(target.DataDir(), ".sidecar.lock"))
	if err != nil {
		return nil, fmt.Errorf("Sidecar lifecycle is busy: %w", err)
	}
	return f, nil
}

func ServeForeground(ctx context.Context, port int, control func(*Server) Control) (exitErr error) {
	if info, _ := Active(ctx); info != nil {
		if port > 0 && info.Port != port {
			return fmt.Errorf("sidecar already running on %s (requested port %d)", info.Addr, port)
		}
		return nil
	}

	bindPort := port
	if bindPort == 0 {
		bindPort = DefaultPort
	}
	dataDir := target.DataDir()
	if err := os.MkdirAll(dataDir, 0700); err != nil {
		return err
	}
	lock, err := claim(filepath.Join(dataDir, ".sidecar.lock"))
	if err != nil {
		return fmt.Errorf("sidecar already starting or stopping: %w", err)
	}
	defer lock.Close()
	wal := journal.Default()
	claimID, err := wal.TrackSelf(ctx, "sidecar")
	if err != nil {
		return err
	}
	defer func() { exitErr = errors.Join(exitErr, wal.Release(context.Background(), claimID)) }()
	srv, err := StartServer(Config{Port: bindPort, DataDir: dataDir, Control: control})
	if err != nil && port == 0 {
		if info, _ := Active(ctx); info != nil {
			return nil
		}
		srv, err = StartServer(Config{Port: 0, DataDir: dataDir, Control: control})
	}
	if err != nil {
		return err
	}

	info := srv.Info()
	raw, err := json.MarshalIndent(info, "", "  ")
	if err == nil {
		err = target.AtomicWriteFile(filepath.Join(dataDir, infoFile), raw, 0o600)
	}
	if err != nil {
		_ = srv.Close()
		return err
	}
	defer removeInfoIfMatches(dataDir, info.PID, info.Token)

	select {
	case <-ctx.Done():
		return srv.Close()
	case <-srv.Done():
		return srv.Close()
	}
}

func Stop(ctx context.Context) (*Status, error) {
	dataDir := target.DataDir()
	info, ok := loadInfo(dataDir)
	if !ok {
		return &Status{Running: false}, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, info.URL+"/api/stop", nil)
	if err != nil {
		return nil, err
	}
	if info.ControlToken != "" {
		req.Header.Set("Authorization", "Bearer "+info.ControlToken)
	} else {
		req.Header.Set("X-Voodoo-Token", info.Token)
	}
	resp, err := controlHTTP.Do(req)
	if err != nil {
		if !connectionRefused(err) {
			return nil, err
		}
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("sidecar stop: HTTP %d", resp.StatusCode)
		}
	}
	// The foreground owner removes metadata only after all managed resources close.
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		// Polling with ReadFile denies FILE_SHARE_DELETE and can block the
		// owner's unlink. Only touch metadata again under the startup lock.
		if lock, lockErr := claim(filepath.Join(dataDir, ".sidecar.lock")); lockErr == nil {
			err := removeInfoIfMatches(dataDir, info.PID, info.Token)
			lock.Close()
			if err != nil {
				return nil, err
			}
			return &Status{Running: false, PID: info.PID, Addr: info.Addr, Port: info.Port}, nil
		}
		if _, err := os.Stat(filepath.Join(dataDir, infoFile)); errors.Is(err, os.ErrNotExist) {
			return &Status{Running: false, PID: info.PID, Addr: info.Addr, Port: info.Port}, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timer.C:
			return nil, errors.New("timed out waiting for Sidecar cleanup")
		case <-tick.C:
		}
	}
}

func probeStatus(ctx context.Context, info Info) (*Status, error) {
	if info.URL == "" || info.Token == "" {
		return nil, errors.New("incomplete sidecar metadata")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, info.URL+"/api/status", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Voodoo-Token", info.Token)
	resp, err := probeHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("status http %d", resp.StatusCode)
	}
	var st Status
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&st); err != nil {
		return nil, err
	}
	if !st.Running {
		return nil, errors.New("sidecar reported not running")
	}
	return &st, nil
}

func loadInfo(dataDir string) (Info, bool) {
	raw, err := os.ReadFile(filepath.Join(dataDir, infoFile))
	if err != nil || len(raw) == 0 {
		return Info{}, false
	}
	var info Info
	if json.Unmarshal(raw, &info) != nil || info.Token == "" || info.Port <= 0 || info.Port > 65535 || info.Addr != "127.0.0.1:"+strconv.Itoa(info.Port) || info.URL != "http://"+info.Addr || info.WSURL != "ws://"+info.Addr {
		return Info{}, false
	}
	return info, true
}

func removeInfoIfMatches(dataDir string, pid int, token string) error {
	for attempt := 0; ; attempt++ {
		info, ok := loadInfo(dataDir)
		if !ok || info.PID != pid || info.Token != token {
			return nil
		}
		err := os.Remove(filepath.Join(dataDir, infoFile))
		if err == nil || os.IsNotExist(err) {
			return nil
		}
		if attempt == 5 {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
}

type wsClient struct {
	ctrlCh   chan []byte
	dataCh   chan []byte
	ctx      context.Context
	cancel   context.CancelFunc
	drops    atomic.Int32
	evicted  atomic.Bool
	sendDone chan struct{}
}

func newWSClient(baseCtx context.Context, ctrlCap, dataCap int) *wsClient {
	ctx, cancel := context.WithCancel(baseCtx)
	var ctrlCh chan []byte
	if ctrlCap > 0 {
		ctrlCh = make(chan []byte, ctrlCap)
	}
	return &wsClient{
		ctrlCh:   ctrlCh,
		dataCh:   make(chan []byte, dataCap),
		ctx:      ctx,
		cancel:   cancel,
		sendDone: make(chan struct{}),
	}
}

func (c *wsClient) enqueueCtrl(b []byte) {
	select {
	case c.ctrlCh <- b:
	default:
		c.evicted.Store(true)
		c.cancel()
	}
}

func (c *wsClient) enqueueData(b []byte) {
	select {
	case c.dataCh <- b:
		c.drops.Store(0)
	default:
		if c.drops.Add(1) > wsMaxDrops {
			c.evicted.Store(true)
			c.cancel()
		}
	}
}

func (c *wsClient) startWriter(conn *websocket.Conn) {
	go func() {
		defer close(c.sendDone)
		writeOne := func(msg []byte) bool {
			wCtx, cancel := context.WithTimeout(c.ctx, wsWritePeriod)
			err := conn.Write(wCtx, websocket.MessageText, msg)
			cancel()
			if err != nil {
				c.evicted.Store(true)
				c.cancel()
				return false
			}
			return true
		}
		for {
			if c.ctrlCh != nil {
				select {
				case msg := <-c.ctrlCh:
					if !writeOne(msg) {
						return
					}
					continue
				default:
				}
			}
			select {
			case <-c.ctx.Done():
				return
			case msg := <-c.ctrlCh:
				if !writeOne(msg) {
					return
				}
			case msg := <-c.dataCh:
				if !writeOne(msg) {
					return
				}
			}
		}
	}()
}

func (c *wsClient) closeConn(conn *websocket.Conn, reason string) {
	c.cancel()
	<-c.sendDone
	code := websocket.StatusNormalClosure
	if c.evicted.Load() {
		code = websocket.StatusPolicyViolation
	} else {
		reason = ""
	}
	_ = conn.Close(code, reason)
}

func isValidIdent(s string) bool {
	if len(s) == 0 || len(s) > 64 || s == "." || s == ".." {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-' || c == '@') {
			return false
		}
	}
	return true
}

func readJSONBody(w http.ResponseWriter, r *http.Request, maxBytes int64, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	err := dec.Decode(dst)
	if err == nil {
		err = dec.Decode(&struct{}{})
		if err == io.EOF {
			return true
		}
		if err == nil {
			err = errors.New("multiple JSON values")
		}
	}

	var maxErr *http.MaxBytesError
	if errors.As(err, &maxErr) {
		writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
		return false
	}
	writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func randHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return ""
	}
	return hex.EncodeToString(b)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func truncateStr(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max]
}
