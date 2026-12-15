package sidecar

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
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

	// net/http keeps a rejected upload active for 500 ms after writing
	// the response. Allow for that grace period and Shutdown's poll backoff.
	httpShutdownTimeout = 2 * time.Second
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
	origins     map[string]bool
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
		origins:     pageOrigins(os.Getenv("VOODOO_SIDECAR_ORIGINS")),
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
	s.httpSrv = &http.Server{
		ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: 50 * time.Second, IdleTimeout: 30 * time.Second,
		MaxHeaderBytes: 16 << 10, Handler: s.localRequests(routes),
	}
	closePreconnectsOnShutdown(s.httpSrv)
	go func() { _ = s.httpSrv.Serve(s.ln) }()
	return s, nil
}

// net/http waits over five seconds for a new connection's first request
// during Shutdown. Drop speculative dials once the listener stops. The
// StateActive hook runs before dispatch, so handlers retain their full grace.
func closePreconnectsOnShutdown(srv *http.Server) {
	var mu sync.Mutex
	pending := make(map[net.Conn]struct{})
	srv.ConnState = func(c net.Conn, state http.ConnState) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case state != http.StateNew:
			delete(pending, c)
		case pending == nil:
			// Accept raced listener shutdown.
			_ = c.Close()
		default:
			pending[c] = struct{}{}
		}
	}
	srv.RegisterOnShutdown(func() {
		mu.Lock()
		conns := pending
		pending = nil
		mu.Unlock()
		for c := range conns {
			_ = c.Close()
		}
	})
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
		ctx, cancel := context.WithTimeout(context.Background(), httpShutdownTimeout)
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
		// Probes, including doctor, must not unlink metadata. Stop and
		// foreground startup own stale metadata under the lifecycle lock.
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
	f, err := claimSidecar(target.DataDir())
	if err != nil {
		return nil, fmt.Errorf("Sidecar lifecycle is busy: %w", err)
	}
	return f, nil
}

func claimSidecar(dataDir string) (*os.File, error) {
	root, err := target.OpenPrivateDir(dataDir, ".", false)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	const name = ".sidecar.lock"
	if info, err := root.Lstat(name); err == nil {
		if !info.Mode().IsRegular() {
			return nil, errors.New("expected a regular Sidecar lock")
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return claim(filepath.Join(dataDir, name))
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
	root, err := target.OpenPrivateDir(dataDir, ".", true)
	if err != nil {
		return err
	}
	defer root.Close()
	lock, err := claimSidecar(dataDir)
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
		err = target.WritePrivate(root, infoFile, raw)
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
		// A missing lock needs no cleanup. Otherwise the foreground owner
		// may have just unlinked metadata and still be releasing its WAL claim.
		if _, err := os.Lstat(filepath.Join(dataDir, ".sidecar.lock")); errors.Is(err, os.ErrNotExist) {
			return &Status{}, nil
		}
		return waitStopped(ctx, dataDir, Info{})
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
	return waitStopped(ctx, dataDir, info)
}

// ServeForeground unlinks metadata, releases its WAL claim and then closes
// the lifecycle lock. Observing only the unlink races immediate recovery.
func waitStopped(ctx context.Context, dataDir string, info Info) (*Status, error) {
	timer := time.NewTimer(30 * time.Second)
	defer timer.Stop()
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		// Polling with ReadFile denies FILE_SHARE_DELETE and can block the
		// owner's unlink. Only touch metadata again under the startup lock.
		if lock, lockErr := claimSidecar(dataDir); lockErr == nil {
			var err error
			if info.PID != 0 {
				err = removeInfoIfMatches(dataDir, info.PID, info.Token)
			}
			if err = errors.Join(err, lock.Close()); err != nil {
				return nil, err
			}
			return &Status{PID: info.PID, Addr: info.Addr, Port: info.Port}, nil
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
	if !st.Running || st.PID != info.PID || st.Addr != info.Addr || st.Port != info.Port || st.URL != info.URL || st.WSURL != info.WSURL {
		return nil, errors.New("sidecar status does not match session")
	}
	return &st, nil
}

func loadInfo(dataDir string) (Info, bool) {
	root, err := target.OpenPrivateDir(dataDir, ".", false)
	if err != nil {
		return Info{}, false
	}
	defer root.Close()
	raw, err := target.ReadPrivate(root, infoFile, 16<<10)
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
	writeError(w, http.StatusBadRequest, "invalid json")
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
