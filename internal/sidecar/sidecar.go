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

	"voodoo/internal/target"
)

const (
	DefaultPort   = 17890
	infoFile      = "sidecar.json"
	wsMaxDrops    = 256
	wsReadLimit   = 1 << 20
	wsWritePeriod = 2 * time.Second
)

var probeHTTP = &http.Client{Timeout: 250 * time.Millisecond}

type Info struct {
	PID       int       `json:"pid"`
	Addr      string    `json:"addr"`
	Port      int       `json:"port"`
	URL       string    `json:"url"`
	WSURL     string    `json:"wsUrl"`
	Token     string    `json:"token"`
	StartedAt time.Time `json:"startedAt"`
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
	Port    int
	DataDir string
	Token   string
}

type Server struct {
	info        Info
	ln          net.Listener
	httpSrv     *http.Server
	baseCancel  context.CancelFunc
	rooms       *roomHub
	bus         *busHub
	states      *stateStore
	relayClient *http.Client
	wg          sync.WaitGroup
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
	s.rooms = &roomHub{baseCtx: baseCtx, wg: &s.wg, rooms: make(map[string]*room)}
	s.bus = &busHub{baseCtx: baseCtx, wg: &s.wg, peers: make(map[string]*busPeer)}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, http.StatusOK, s.Status()) })
	mux.HandleFunc("POST /api/stop", s.handleStop)
	mux.HandleFunc("GET /ws/room/{room}", s.rooms.handleWS)
	mux.HandleFunc("GET /ws/bus", s.bus.handleWS)
	mux.HandleFunc("POST /api/bus", s.bus.handleHTTPPublish)
	mux.HandleFunc("GET /api/state/{app}", s.states.handleListApp)
	mux.HandleFunc("GET /api/state/{app}/{slot}", s.states.handleGet)
	mux.HandleFunc("PUT /api/state/{app}/{slot}", s.states.handleSave)
	mux.HandleFunc("POST /api/state/{app}/{slot}", s.states.handleSave)
	mux.HandleFunc("POST /api/state/{app}/{slot}/branch", s.states.handleBranch)
	mux.HandleFunc("DELETE /api/state/{app}/{slot}", s.states.handleDelete)
	mux.HandleFunc("POST /api/relay", s.handleRelay)

	s.httpSrv = &http.Server{ReadHeaderTimeout: 5 * time.Second, Handler: s.withAuthAndCORS(mux)}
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
	var err error
	s.closeOnce.Do(func() {
		s.baseCancel()
		ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
		err = s.httpSrv.Shutdown(ctx)
		cancel()
		_ = s.httpSrv.Close()
		_ = s.ln.Close()
		s.wg.Wait()
		close(s.stopCh)
	})
	return err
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
		removeInfoIfMatches(dataDir, info.PID, info.Token)
		return nil, nil
	}
	return &info, st
}

func Ensure(ctx context.Context, port int) (*Info, *Status, error) {
	if info, st := Active(ctx); info != nil {
		if port > 0 && info.Port != port {
			return nil, nil, fmt.Errorf("sidecar already running on %s (requested port %d)", info.Addr, port)
		}
		st.Reused = true
		return info, st, nil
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

func ServeForeground(ctx context.Context, port int) error {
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
	srv, err := StartServer(Config{Port: bindPort, DataDir: dataDir})
	if err != nil && port == 0 {
		if info, _ := Active(ctx); info != nil {
			return nil
		}
		srv, err = StartServer(Config{Port: 0, DataDir: dataDir})
	}
	if err != nil {
		return err
	}

	info := srv.Info()
	raw, err := json.MarshalIndent(info, "", "  ")
	if err == nil {
		err = atomicWriteFile(filepath.Join(dataDir, infoFile), raw, 0o600)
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
		return nil
	}
}

func Stop(ctx context.Context) (*Status, error) {
	dataDir := target.DataDir()
	info, ok := loadInfo(dataDir)
	if !ok {
		return &Status{Running: false}, nil
	}
	if req, err := http.NewRequestWithContext(ctx, http.MethodPost, info.URL+"/api/stop", nil); err == nil {
		req.Header.Set("X-Voodoo-Token", info.Token)
		if resp, err := probeHTTP.Do(req); err == nil {
			resp.Body.Close()
		}
	}
	removeInfoIfMatches(dataDir, info.PID, info.Token)
	for deadline := time.Now().Add(time.Second); time.Now().Before(deadline); {
		if _, err := probeStatus(ctx, info); err != nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	return &Status{Running: false, PID: info.PID, Addr: info.Addr, Port: info.Port}, nil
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
	if json.Unmarshal(raw, &info) != nil || info.Addr == "" || info.Token == "" {
		return Info{}, false
	}
	return info, true
}

func removeInfoIfMatches(dataDir string, pid int, token string) {
	if info, ok := loadInfo(dataDir); ok && info.PID == pid && info.Token == token {
		_ = os.Remove(filepath.Join(dataDir, infoFile))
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

func (c *wsClient) startWriter(wg *sync.WaitGroup, conn *websocket.Conn) {
	wg.Add(1)
	go func() {
		defer wg.Done()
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

func atomicWriteFile(path string, data []byte, perm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + "." + randHex(6) + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	for i := 0; i < 4; i++ {
		err := os.Rename(tmp, path)
		if err == nil {
			return nil
		}
		if i < 3 {
			time.Sleep(15 * time.Millisecond)
			continue
		}
		_ = os.Remove(tmp)
		return err
	}
	return nil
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
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body too large")
			return false
		}
		writeError(w, http.StatusBadRequest, "invalid json: "+err.Error())
		return false
	}
	return true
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
