package replay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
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

	"voodoo/internal/proto"
)

func start(t *testing.T, tape Tape, rules ...Rule) *Server {
	t.Helper()
	srv, err := Start(t.Context(), tape, rules, 0)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := srv.Close(); err != nil {
			t.Error(err)
		}
	})
	return srv
}

func request(t *testing.T, method, url, body string, modify func(*http.Request)) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	if modify != nil {
		modify(req)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Error(err)
		return 0, ""
	}
	return resp.StatusCode, string(b)
}

func TestRecordModifyReplay(t *testing.T) {
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Query().Get("token") != "secret-query" {
			t.Error("incoming request mismatch")
		}
		w.Header().Set("Set-Cookie", "sid=secret-cookie")
		w.Header().Set("Authorization", "Bearer secret-auth")
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{"state":1}`)
	}))
	defer source.Close()
	const route = "/api/test?token=secret-query"
	const payload = "secret-request"
	e, err := Record(t.Context(), Request{Method: "POST", URL: source.URL + route, Body: []byte(payload)})
	if err != nil {
		t.Fatal(err)
	}
	source.Close()
	if e.Status != 201 || e.ContentType != "application/json" || string(e.Body) != `{"state":1}` {
		t.Fatalf("recorded %+v", e)
	}
	tape := Tape{Exchanges: []Exchange{e}}
	file := filepath.Join(t.TempDir(), "recording.json")
	if err = tape.Save(file); err != nil {
		t.Fatal(err)
	}
	buf, err := os.ReadFile(file)
	if err != nil || bytes.Contains(buf, []byte("secret-")) || bytes.Contains(buf, []byte(base64.StdEncoding.EncodeToString([]byte(payload)))) {
		t.Fatal("credential persisted", err)
	}
	loaded, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	if err = loaded.Save(file); err != nil {
		t.Fatal(err)
	}
	saved, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(saved, buf) {
		t.Fatal("tape serialization is nondeterministic", err)
	}
	rule := Rule{Method: "POST", Path: "/api/test", Status: 202, Body: []byte(`{"state":2}`), LatencyMS: 30}
	srv := start(t, loaded, rule)
	rule.Body[0] = '!'
	begin := time.Now()
	code, text := request(t, "POST", srv.URL+route, payload, nil)
	if code != 202 || text != `{"state":2}` || time.Since(begin) < 25*time.Millisecond {
		t.Fatalf("%d %s %v", code, text, time.Since(begin))
	}
	if string(loaded.Exchanges[0].Body) != `{"state":1}` {
		t.Fatal("override mutated the source tape")
	}
	for _, bad := range []struct{ path, body string }{{route, "wrong"}, {"/api/other", payload}, {"/api/test?token=wrong", payload}} {
		if code, _ := request(t, "POST", srv.URL+bad.path, bad.body, nil); code != 404 {
			t.Errorf("matched %v", bad)
		}
	}
}

func TestLiveWSRoundTrip(t *testing.T) {
	wsBytes := bytes.Repeat([]byte{0, 1, 2, 3, 0xff}, 1024)
	gzipFrame, err := proto.Wrap("gzip", []byte{8, 42})
	if err != nil {
		t.Fatal(err)
	}
	source := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionNoContextTakeover})
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.CloseNow()
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		op, b, err := conn.Read(ctx)
		if err != nil || op != websocket.MessageText || string(b) != "secret-ws" {
			t.Error("read", err)
			return
		}
		for _, payload := range [][]byte{wsBytes, gzipFrame} {
			if err = conn.Write(ctx, websocket.MessageBinary, payload); err != nil {
				t.Error("write", err)
				return
			}
		}
	}))
	defer source.Close()
	script := []Frame{{Send: true, Opcode: 1, Data: []byte("secret-ws")}, {Opcode: 2}, {Opcode: 2}}
	e, err := Record(t.Context(), Request{URL: "ws" + strings.TrimPrefix(source.URL, "http") + "/stream", Frames: script})
	if err != nil {
		t.Fatal(err)
	}
	source.Close()
	if len(e.Frames) != 3 || len(e.Frames[0].Data) != 0 || e.Frames[0].Hash == "" || !bytes.Equal(e.Frames[1].Data, wsBytes) || !bytes.Equal(e.Frames[2].Data, gzipFrame) {
		t.Fatal("bad WS recording")
	}
	file := filepath.Join(t.TempDir(), "ws.json")
	if err = (Tape{Exchanges: []Exchange{e}}).Save(file); err != nil {
		t.Fatal(err)
	}
	saved, err := Load(file)
	if err != nil {
		t.Fatal(err)
	}
	changed := []Frame{e.Frames[0], e.Frames[1], e.Frames[2]}
	changed[2].Data, err = proto.Edit("proto", "gzip", gzipFrame, "1", []byte("43"))
	if err != nil {
		t.Fatal(err)
	}
	srv := start(t, saved, Rule{Method: "WS", Path: "/stream", Frames: changed})
	replayed, err := Record(t.Context(), Request{URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/stream", Frames: script})
	if err != nil {
		t.Fatal(err)
	}
	edited, err := proto.Unwrap("gzip", replayed.Frames[2].Data)
	if err != nil || !bytes.Equal(edited, []byte{8, 43}) || !bytes.Equal(replayed.Frames[1].Data, wsBytes) {
		t.Fatalf("%x %v", edited, err)
	}
	script[0].Data = []byte("wrong-input")
	if _, err = Record(t.Context(), Request{URL: "ws" + strings.TrimPrefix(srv.URL, "http") + "/stream", Frames: script}); err == nil {
		t.Fatal("wrong input accepted")
	}
}

func TestReplayBoundaries(t *testing.T) {
	for _, url := range []string{"https://example.test/", "http://localhost:8080/", "http://127.0.0.1/", "http://[::1]:80/", "http://127.0.0.1@10.0.0.1:80/", "http://u:p@127.0.0.1:1234/", "ws://127.0.0.1:0/a", "file:///tmp"} {
		if _, err := Record(t.Context(), Request{URL: url}); err == nil {
			t.Errorf("accepted %q", url)
		}
	}
	var hits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { hits.Add(1) }))
	defer target.Close()
	redirect := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer redirect.Close()
	ex, err := Record(t.Context(), Request{URL: redirect.URL})
	if err != nil || ex.Status != 302 || hits.Load() != 0 {
		t.Fatal("followed redirect", err, hits.Load())
	}
	tape := Tape{Exchanges: []Exchange{{Path: "/x", Body: []byte("one")}, {Path: "/x", Body: []byte("two")}}}
	s := start(t, tape)
	for _, want := range []string{"one", "two", "one"} {
		if status, got := request(t, "GET", s.URL+"/x", "", nil); status != 200 || got != want {
			t.Fatal(status, got, want)
		}
	}
	for _, modify := range []func(*http.Request){
		func(r *http.Request) { r.Host = "example.test" },
		func(r *http.Request) { r.Header.Set("Origin", "http://example.test") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
		func(r *http.Request) { r.Header.Add("Origin", s.URL); r.Header.Add("Origin", s.URL) },
	} {
		if status, _ := request(t, "GET", s.URL+"/x", "", modify); status != 403 {
			t.Errorf("origin bypass: %d", status)
		}
	}
	for _, rule := range []Rule{{Path: "/x", LatencyMS: -1}, {Path: "/x", Status: 999}, {Path: "/x", ContentType: "x\r\nBad: header"}, {Path: "/missing"}, {Path: "/x", Frames: []Frame{{Opcode: 2}}}} {
		if _, err = prepare(tape, []Rule{rule}); err == nil {
			t.Errorf("accepted %+v", rule)
		}
	}
}

func TestShutdownCancelsOpenWebSocket(t *testing.T) {
	srv := start(t, Tape{Exchanges: []Exchange{{Path: "/open", Method: "WS", Frames: []Frame{{Send: true, Opcode: 1, Data: []byte("pending")}}}}})
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	c, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+"/open", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	closed := make(chan error, 1)
	go func() { closed <- srv.Close() }()
	select {
	case err = <-closed:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("server did not release open WebSocket")
	}
	if _, _, err = c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatal("socket still open", err)
	}
	listener, err := net.Listen("tcp4", strings.TrimPrefix(srv.URL, "http://"))
	if err != nil {
		t.Fatal("port still in use", err)
	}
	_ = listener.Close()
}

func TestProgrammaticTapeRedactsClientFrames(t *testing.T) {
	body := []byte("client-session")
	tape := Tape{Exchanges: []Exchange{{Method: "WS", Path: "/sync", Frames: []Frame{{Send: true, Opcode: 2, Data: body}}}}}
	path := filepath.Join(t.TempDir(), "direct.json")
	if err := tape.Save(path); err != nil {
		t.Fatal(err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	f := got.Exchanges[0].Frames[0]
	if len(f.Data) != 0 || f.Hash != digest(body) || !bytes.Equal(tape.Exchanges[0].Frames[0].Data, body) {
		t.Fatal("client frame was persisted or source mutated")
	}
}

func TestConcurrentDeterminism(t *testing.T) {
	srv := start(t, Tape{Exchanges: []Exchange{{Path: "/", Body: []byte("a")}, {Path: "/", Body: []byte("b")}}})
	var wg sync.WaitGroup
	var first, second atomic.Int32
	for range 6 {
		wg.Go(func() {
			for range 4 {
				code, val := request(t, "GET", srv.URL+"/", "", nil)
				if code != 200 {
					t.Error(code)
					return
				}
				switch val {
				case "a":
					first.Add(1)
				case "b":
					second.Add(1)
				default:
					t.Error(val)
				}
			}
		})
	}
	wg.Wait()
	if first.Load() != 12 || second.Load() != 12 {
		t.Fatal(first.Load(), second.Load())
	}
}

func TestLoadRejectsBadTapes(t *testing.T) {
	file := filepath.Join(t.TempDir(), "tape.json")
	for _, bad := range []string{
		`{"exchanges":[` + strings.Repeat("null,", 32000) + `null]}`,
		`{"exchanges":[]}`, `{"exchanges":[{"path":"/","method":"POST","secret":"no"}]}`,
		`{"exchanges":[{"path":"/","method":"WS","frames":[{"opcode":12}]}]}`,
		`{"exchanges":[{"path":"/","method":"GET"}]} {}`,
		`{"exchanges":[{"path":"//example.test"}]}`,
	} {
		if err := os.WriteFile(file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(file); err == nil {
			t.Fatal("accepted invalid tape", bad)
		}
	}
	r := Rule{Body: []byte{}}
	b, err := json.Marshal(r)
	if err != nil || !bytes.Contains(b, []byte(`"body":""`)) {
		t.Fatal("empty override lost")
	}
}

func TestRejectInvalidTapeBeforeBinding(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Start(ctx, Tape{}, nil, 0); err != context.Canceled {
		t.Fatal(err)
	}
	for _, ex := range []Exchange{{Path: "/", Method: "CONNECT"}, {Path: "/%zz"}, {Path: "/", QueryHash: "a"}, {Path: "/", BodyHash: strings.Repeat("z", 64)}, {Path: "/", ContentEncoding: "chunked"}, {Path: "/", Method: "WS"}, {Path: "/", Frames: make([]Frame, maxFrames+1)}} {
		if s, err := Start(t.Context(), Tape{Exchanges: []Exchange{ex}}, nil, 0); err == nil {
			s.Close()
			t.Fatalf("invalid exchange %s %q", ex.Method, ex.Path)
		}
	}
	for _, req := range []Request{{URL: strings.Repeat("x", 8193)}, {URL: "ws://127.0.0.1:1/"}, {URL: "http://127.0.0.1:1/", Frames: []Frame{{Opcode: 1}}}} {
		if _, err := Record(t.Context(), req); err == nil {
			t.Fatal("accepted malformed recording")
		}
	}
	dir := t.TempDir()
	for _, path := range []string{dir, filepath.Join(dir, "missing")} {
		if _, err := Load(path); err == nil {
			t.Fatal(path)
		}
	}
}
