package studio

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/graph"
	"voodoo/internal/shader"
	"voodoo/internal/sidecar"
	"voodoo/internal/trace"
)

func testBackend() Backend {
	var mu sync.Mutex
	current := "main"
	mods := []Mod{{ID: "first", Priority: 5}, {ID: "second", Priority: 10}}
	return Backend{
		Targets: func(ctx context.Context) ([]Target, error) {
			return []Target{{ID: "self", Name: "<script>alert(1)</script>", PID: os.Getpid(), Kind: "vdptest"}}, ctx.Err()
		},
		Graph: func(ctx context.Context, target string) ([]graph.Node, error) {
			if target != "self" {
				return nil, errors.New("backend secret")
			}
			return []graph.Node{{ID: "window", Kind: graph.VDP, Name: "Studio"}, {ID: "button", Parent: "window", Role: "button"}}, ctx.Err()
		},
		Branches: func(ctx context.Context, target string) ([]Branch, error) {
			mu.Lock()
			defer mu.Unlock()
			return []Branch{{Name: "main", Current: current == "main"}, {Name: "qa", Current: current == "qa", Parents: []string{"main"}}}, ctx.Err()
		},
		Checkout: func(ctx context.Context, target, name string) error {
			if target != "self" || (name != "main" && name != "qa") {
				return errors.New("invalid branch")
			}
			mu.Lock()
			current = name
			mu.Unlock()
			return ctx.Err()
		},
		Mods: func(ctx context.Context, target string) ([]Mod, error) {
			mu.Lock()
			defer mu.Unlock()
			return slices.Clone(mods), ctx.Err()
		},
		Undo: func(ctx context.Context, target, name string) error {
			mu.Lock()
			defer mu.Unlock()
			i := slices.IndexFunc(mods, func(m Mod) bool { return m.ID == name })
			if target != "self" || i < 0 {
				return errors.New("mod not installed")
			}
			mods = slices.Delete(mods, i, i+1)
			return ctx.Err()
		},
		Inspect: func(ctx context.Context, format string, data []byte) (any, error) {
			return fmt.Sprintf("%s:%x", format, sha256.Sum256(data)), ctx.Err()
		},
	}
}

func start(t *testing.T, b Backend) *Server {
	t.Helper()
	s, err := Start(t.Context(), 0, b)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func request(t *testing.T, s *Server, method, path, body string, status int, modify ...func(*http.Request)) (http.Header, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, s.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+s.Token)
	r.Header.Set("Origin", s.URL)
	r.Header.Set("Content-Type", "application/json")
	for _, f := range modify {
		f(r)
	}
	res, err := http.DefaultClient.Do(r)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != status || bytes.Contains(b, []byte(s.Token)) || bytes.Contains(b, []byte("backend secret")) {
		t.Fatalf("%s %s: unexpected response %d (%d bytes)", method, r.URL.Path, res.StatusCode, len(b))
	}
	return res.Header, b
}

func TestAccessAndAssets(t *testing.T) {
	s := start(t, testBackend())
	if !strings.HasPrefix(s.URL, "http://127.0.0.1:") {
		t.Fatal(s.URL)
	}
	if token, err := hex.DecodeString(s.Token); err != nil || len(token) != 32 {
		t.Fatal("invalid token")
	}
	if data, err := json.Marshal(s); err != nil || bytes.Contains(data, []byte(s.Token)) {
		t.Fatal("secret in server metadata")
	}
	noAuth := func(r *http.Request) { r.Header.Del("Authorization") }
	request(t, s, "GET", "/favicon.ico", "", http.StatusNoContent, noAuth)
	request(t, s, "GET", "/favicon.ico?target=self", "", http.StatusUnauthorized, noAuth)
	for _, path := range []string{"/api/targets", "/api/targets?token=" + s.Token, "/api/graph?target=self", "/api/branches?target=self", "/api/mods?target=self", "/ws/events"} {
		h, _ := request(t, s, "GET", path, "", 401, noAuth)
		if !strings.HasPrefix(h.Get("WWW-Authenticate"), "Bearer ") {
			t.Error("missing bearer challenge")
		}
	}
	for _, path := range []string{"/api/undo", "/api/checkout", "/api/inspect?format=wasm", "/api/ticket"} {
		request(t, s, "POST", path, "{}", 401, noAuth)
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Header.Add("Authorization", "Bearer "+s.Token) },
		func(r *http.Request) { r.Header.Set("Authorization", "Bearer wrong") },
		func(r *http.Request) { r.Header.Set("Authorization", "Basic "+s.Token) },
	} {
		request(t, s, "GET", "/api/targets", "", 401, change)
	}
	for _, change := range []func(*http.Request){
		func(r *http.Request) { r.Host = "attacker.test" },
		func(r *http.Request) { r.Header.Set("Origin", s.URL+".attacker.test") },
		func(r *http.Request) { r.Header.Set("Origin", "null") },
		func(r *http.Request) { r.Header.Add("Origin", s.URL) },
		func(r *http.Request) { r.Header.Set("Origin", strings.Replace(s.URL, "http:", "https:", 1)) },
	} {
		request(t, s, "GET", "/api/targets", "", 403, change)
	}
	for _, asset := range []struct{ path, name, mime string }{{"/", "index.html", "text/html"}, {"/studio.js", "studio.js", "text/javascript"}, {"/labs.js", "labs.js", "text/javascript"}, {"/drivers.js", "drivers.js", "text/javascript"}, {"/studio.css", "studio.css", "text/css"}} {
		h, data := request(t, s, "GET", asset.path, "", 200, noAuth)
		local, err := os.ReadFile(asset.name)
		if err != nil || len(local) == 0 || !bytes.Equal(data, local) || !strings.HasPrefix(h.Get("Content-Type"), asset.mime) {
			t.Fatalf("asset integrity: %s", asset.name)
		}
		csp := h.Get("Content-Security-Policy")
		for _, policy := range []string{"default-src 'none'", "script-src 'self'", "style-src 'self'", "frame-ancestors 'none'", "base-uri 'none'", "connect-src 'self' ws" + s.URL[4:], "require-trusted-types-for 'script'"} {
			if !strings.Contains(csp, policy) {
				t.Errorf("missing CSP policy %s", policy)
			}
		}
		if strings.Contains(csp, "unsafe-") || h.Get("Access-Control-Allow-Origin") != "" || h.Get("Cache-Control") != "no-store" || h.Get("X-Content-Type-Options") != "nosniff" {
			t.Error("unsafe studio response headers")
		}
	}
	request(t, s, "GET", "/../studio.go", "", 404)
	request(t, s, "GET", "/studio.js?file=studio.go", "", 400)
}

func TestNoUnsafeSinks(t *testing.T) {
	script, err := assets.ReadFile("studio.js")
	if err != nil {
		t.Fatal(err)
	}
	labs, err := assets.ReadFile("labs.js")
	if err != nil {
		t.Fatal(err)
	}
	drivers, err := assets.ReadFile("drivers.js")
	if err != nil {
		t.Fatal(err)
	}
	script = bytes.Join([][]byte{script, labs, drivers}, []byte("\n"))
	html, err := assets.ReadFile("index.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, sink := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "Function(", "createContextualFragment", "localStorage", "sessionStorage", "document.cookie", "?token="} {
		if bytes.Contains(script, []byte(sink)) {
			t.Errorf("unexpected sink %s", sink)
		}
	}
	if regexp.MustCompile(`\b(?:eval|Function)\s*\(|\b(?:innerHTML|outerHTML|srcdoc)\b`).Match(script) {
		t.Error("unsafe script sink")
	}
	if regexp.MustCompile(`(?i)\son[a-z]+\s*=|javascript:|<script[^>]*>\s*[^<\s]`).Match(html) {
		t.Error("inline script")
	}
	for _, match := range regexp.MustCompile(`get\("([a-z-]+)"\)`).FindAllSubmatch(script, -1) {
		if !bytes.Contains(html, []byte(`id="`+string(match[1])+`"`)) {
			t.Errorf("missing element %s", match[1])
		}
	}
	for _, panel := range []string{"activity", "drivers", "graph", "wire", "branches", "mods", "mcp", "blueprint", "trace", "shader"} {
		if !bytes.Contains(html, []byte(`data-panel="`+panel+`"`)) || !bytes.Contains(html, []byte(`id="panel-`+panel+`"`)) {
			t.Errorf("missing panel %s", panel)
		}
	}
}

func TestLiveAPI(t *testing.T) {
	s := start(t, testBackend())
	get := func(path string, out any) {
		t.Helper()
		_, data := request(t, s, "GET", path, "", 200)
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}
	var targets []Target
	get("/api/targets", &targets)
	if len(targets) != 1 || targets[0].PID != os.Getpid() || targets[0].Name != "<script>alert(1)</script>" {
		t.Fatal(targets)
	}
	var nodes []graph.Node
	get("/api/graph?target=self", &nodes)
	if len(nodes) != 2 || nodes[1].Parent != nodes[0].ID {
		t.Fatal(nodes)
	}
	request(t, s, "GET", "/api/graph?target=missing", "", 502)
	request(t, s, "GET", "/api/graph?target=self&target=two", "", 400)
	request(t, s, "GET", "/api/branches", "", 400)
	var branches []Branch
	get("/api/branches?target=self", &branches)
	if len(branches) != 2 || !branches[0].Current {
		t.Fatal(branches)
	}
	request(t, s, "POST", "/api/checkout", `{"target":"self","name":"qa"}`, 204)
	get("/api/branches?target=self", &branches)
	if !branches[1].Current || branches[0].Current {
		t.Fatal(branches)
	}
	for _, body := range []string{`{"target":"self"}`, `{"target":"self","name":"first","extra":0}`, `{"target":"self","name":"first"}{}`, `{"target":"self","name":"\u0000"}`, strings.Repeat(" ", 4096) + "{}"} {
		request(t, s, "POST", "/api/undo", body, 400)
	}
	var mods []Mod
	get("/api/mods?target=self", &mods)
	if len(mods) != 2 {
		t.Fatal(mods)
	}
	request(t, s, "POST", "/api/undo", `{"target":"self","name":"first"}`, 204)
	get("/api/mods?target=self", &mods)
	if len(mods) != 1 || mods[0].ID != "second" {
		t.Fatal(mods)
	}
	for format, input := range map[string]string{"wasm": "\x00asm\x01\x00\x00\x00", "protobuf": "\x08\x96\x01", "msgpack": "\x81\xa1a\x01"} {
		_, got := request(t, s, "POST", "/api/inspect?format="+format, input, 200)
		if string(got) != fmt.Sprintf(`"%s:%x"`, format, sha256.Sum256([]byte(input))) {
			t.Fatalf("binary upload changed for %s", format)
		}
	}
	request(t, s, "POST", "/api/inspect?format=eval", "input", 400)
	request(t, s, "POST", "/api/inspect?format=wasm", "", 400)
}

func TestWebSockets(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	src := make(chan Event, 8)
	b := testBackend()
	b.Events = func(context.Context) (<-chan Event, error) { return src, nil }
	s := start(t, b)
	dial := func(status int, options *websocket.DialOptions) *websocket.Conn {
		t.Helper()
		c, response, err := websocket.Dial(ctx, "ws"+s.URL[4:]+"/ws/events", options)
		if response == nil || response.StatusCode != status || (err == nil) != (status == 101) {
			t.Fatalf("upgrade expected %d, got %v, %v", status, response, err)
		}
		if c != nil {
			t.Cleanup(func() { c.CloseNow() })
		}
		return c
	}
	auth := http.Header{"Authorization": []string{"Bearer " + s.Token}}
	dial(401, nil)
	auth.Set("Origin", "http://malicious.test")
	dial(403, &websocket.DialOptions{HTTPHeader: auth})
	auth.Del("Origin")
	direct := dial(101, &websocket.DialOptions{HTTPHeader: auth})
	s.Publish(Event{Kind: "bus", Name: "selected", Target: "self", Data: json.RawMessage(`{"id":1}`)})
	_, raw := request(t, s, "POST", "/api/ticket", "", 200)
	var key struct{ Ticket string }
	if err := json.Unmarshal(raw, &key); err != nil || key.Ticket == "" {
		t.Fatal("missing ticket")
	}
	opts := &websocket.DialOptions{Subprotocols: []string{"voodoo.events", "ticket." + key.Ticket}}
	dial(401, opts)
	opts.HTTPHeader = http.Header{"Origin": []string{s.URL}}
	browser := dial(101, opts)
	if browser.Subprotocol() != "voodoo.events" {
		t.Fatal("wrong negotiated protocol")
	}
	dial(401, opts)
	s.mu.Lock()
	s.tickets[key.Ticket] = time.Now().Add(-time.Second)
	s.mu.Unlock()
	dial(401, opts)
	src <- Event{Kind: "mcp", Name: "query_graph", Data: json.RawMessage(`{"password":"secret"}`), Status: "ok", DurationMS: 1.5}
	src <- Event{Kind: "wire", Name: "capture", Data: json.RawMessage(`{"format":"protobuf","base64":"CAI="}`)}
	close(src)
	for _, c := range []*websocket.Conn{direct, browser} {
		for i, kind := range []string{"bus", "mcp", "wire"} {
			typ, data, err := c.Read(ctx)
			if err != nil || typ != websocket.MessageText || bytes.Contains(data, []byte("secret")) {
				t.Fatalf("read %s: %v", kind, err)
			}
			var event Event
			if err := json.Unmarshal(data, &event); err != nil || event.Kind != kind || event.Sequence != uint64(i+1) || event.At.IsZero() {
				t.Fatalf("event %d: %s (%v)", i, data, err)
			}
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*websocket.Conn{direct, browser} {
		if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
			t.Fatalf("WebSocket left open: %v", err)
		}
	}
	if conn, err := net.DialTimeout("tcp4", strings.TrimPrefix(s.URL, "http://"), time.Second); err == nil {
		conn.Close()
		t.Fatal("listener left open")
	}
}

func TestBoundedHistoryAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s, err := Start(ctx, 0, testBackend())
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.Publish(Event{Kind: "bus", Name: s.Token})
	s.Publish(Event{Kind: "bus", Data: json.RawMessage("invalid")})
	s.Publish(Event{Kind: "bus", Data: make([]byte, 65537)})
	for i := 0; i < 300; i++ {
		s.Publish(Event{Kind: "bus", Name: "event"})
	}
	if len(s.history) != 256 || s.sequence != 300 {
		t.Fatalf("unbounded or invalid history %d / %d", len(s.history), s.sequence)
	}
	payload := json.RawMessage(`"` + strings.Repeat("q", 40000) + `"`)
	for i := 0; i < 60; i++ {
		s.Publish(Event{Kind: "bus", Name: "large", Data: payload})
	}
	if s.historyBytes > 2<<20 || len(s.history) >= 60 {
		t.Fatal("history byte cap")
	}
	cancel()
	select {
	case <-s.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown timed out")
	}
}

func TestStartupAndConcurrentClose(t *testing.T) {
	if _, err := Start(t.Context(), 0, Backend{}); err == nil {
		t.Fatal("incomplete backend")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Start(ctx, 0, testBackend()); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	b := testBackend()
	b.Events = func(context.Context) (<-chan Event, error) { return nil, errors.New("no event source") }
	if _, err := Start(t.Context(), 0, b); err == nil {
		t.Fatal("missing event source")
	}
	b = testBackend()
	entered := make(chan struct{})
	b.Targets = func(ctx context.Context) ([]Target, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	s := start(t, b)
	port, err := strconv.Atoi(strings.TrimPrefix(s.URL, "http://127.0.0.1:"))
	if err != nil {
		t.Fatal(err)
	}
	if other, err := Start(t.Context(), port, testBackend()); err == nil {
		other.Close()
		t.Fatal("port collision")
	}
	ctx, cancel = context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	req, err := http.NewRequestWithContext(ctx, "GET", s.URL+"/api/targets", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	wg.Go(func() {
		if resp, err := http.DefaultClient.Do(req); err == nil {
			resp.Body.Close()
		}
	})
	select {
	case <-entered:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for i := 0; i < 3; i++ {
		wg.Go(func() {
			for range 300 {
				s.Publish(Event{Kind: "bus", Name: "pulse"})
			}
		})
		wg.Go(func() {
			if err := s.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil || len(s.clients) != 0 || len(s.tickets) != 0 || len(s.history) > 0 {
		t.Fatal("failed to drain studio")
	}
}

func TestTicketCapAndInputBounds(t *testing.T) {
	b := testBackend()
	b.Inspect = func(context.Context, string, []byte) (any, error) { return nil, errors.New("backend secret") }
	s := start(t, b)
	for range 32 {
		request(t, s, "POST", "/api/ticket", "", 200)
	}
	request(t, s, "POST", "/api/ticket", "", 429)
	request(t, s, "POST", "/api/inspect?format=wasm", "invalid", 422)
	request(t, s, "POST", "/api/inspect?format=wasm", strings.Repeat("x", 10<<20+1), 413)
	request(t, s, "POST", "/api/inspect?format=wasm&format=other", "invalid", 400)
	request(t, s, "GET", "/api/graph?target=self&token=bad", "", 400)
	request(t, s, "GET", "/api/graph?target=self;other", "", 400)
}

func TestLiveSidecarEvent(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	sc, err := sidecar.StartServer(sidecar.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	info := sc.Info()
	dial := func(url, token string) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + token}}})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	bus := dial(info.WSURL+"/ws/bus?app=qa", info.Token)
	defer bus.CloseNow()
	s := start(t, testBackend())
	observer := dial("ws"+s.URL[4:]+"/ws/events", s.Token)
	defer observer.CloseNow()
	for _, msg := range []string{
		`{"type":"subscribe","topic":"qa.*"}`,
		`{"type":"publish","topic":"qa.selected","data":{"id":71}}`,
	} {
		if err := bus.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	_, raw, err := bus.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var e struct {
		FromApp, Topic string
		Data           json.RawMessage
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		t.Fatal(err)
	}
	s.Publish(Event{Kind: "bus", Name: e.Topic, Target: e.FromApp, Data: e.Data})
	_, raw, err = observer.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var event Event
	if json.Unmarshal(raw, &event) != nil || event.Target != "qa" || event.Name != "qa.selected" || string(event.Data) != `{"id":71}` {
		t.Fatal("sidecar event changed")
	}
	rawSelected := bytes.Clone(raw)
	const private = "do-not-display"
	if err := bus.Write(ctx, websocket.MessageText, []byte(`{"type":"publish","topic":"qa.changed","data":{"id":72,"headers":{"Authorization":"do-not-display"}}}`)); err != nil {
		t.Fatal(err)
	}
	_, raw, err = bus.Read(ctx)
	if err != nil || json.Unmarshal(raw, &e) != nil || !bytes.Contains(e.Data, []byte(private)) {
		t.Fatal("missing original bus payload")
	}
	s.Publish(Event{Kind: "bus", Name: e.Topic, Target: e.FromApp, Data: e.Data})
	// The host can deliver reserved topics directly. Their entire payload
	// must stay private, even strings unrelated to credential field names.
	s.Publish(Event{Kind: "bus", Name: "vm.watch", Target: "local", Data: json.RawMessage(`{"driver":"vm","event":"vm.watch","sequence":4,"extra":"` + s.Token + `"}`)})
	s.Publish(Event{Kind: "bus", Name: "vm.watch", Target: "local", Data: json.RawMessage(`{"driver":"vm","event":"vm.watch","sequence":5,"extra":"do-not-display"}`)})
	replay := dial("ws"+s.URL[4:]+"/ws/events", s.Token)
	defer replay.CloseNow()
	if _, data, err := replay.Read(ctx); err != nil || !bytes.Equal(data, rawSelected) {
		t.Fatal("initial event missing from replay")
	}
	for _, c := range []*websocket.Conn{observer, replay} {
		for i, want := range []struct{ topic, data string }{
			{"qa.changed", `{"headers":{"Authorization":"[redacted]"},"id":72}`},
			{"vm.watch", `{"sequence":5,"driver":"vm","event":"vm.watch"}`},
		} {
			_, data, err := c.Read(ctx)
			var got Event
			if err != nil || json.Unmarshal(data, &got) != nil || got.Name != want.topic || got.Sequence != uint64(i+2) ||
				string(got.Data) != want.data || bytes.Contains(data, []byte(private)) || bytes.Contains(data, []byte(s.Token)) {
				t.Fatalf("unexpected live or replayed summary for %s", want.topic)
			}
		}
	}
}

func TestStudioCommands(t *testing.T) {
	const bp = `{"target":"chrome:isolated","id":"studio-signal","priority":0,"nodes":[{"id":"clock","kind":"trigger","op":"timer","value":"2s","x":56,"y":72},{"id":"pulse","kind":"action","op":"bus.publish","args":{"topic":"studio.pulse","data":{"source":"Studio"}}}],"edges":[{"from":"clock","to":"pulse"}]}`
	const suffix = "?target=chrome%3Aisolated"
	const patch = `{"mod":"studio-pass.c1","canvas":"c1","pass":"xray"}`
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	rec, err := trace.New("chrome:isolated", trace.TraceFilter{})
	if err != nil {
		t.Fatal(err)
	}
	defer rec.Close()
	rec.Record(trace.TraceEvent{Source: "bus", Topic: "studio.pulse", Data: json.RawMessage(`{"score":100}`)})
	b := testBackend()
	command := make(chan string, 16)
	b.Command = func(ctx context.Context, op, target string, payload json.RawMessage) (any, error) {
		if target != "chrome:isolated" {
			return nil, errors.New("backend secret")
		}
		command <- op
		switch op {
		case "trace.snapshot", "trace.stop":
			return rec.Snapshot(), nil
		case "trace.wish":
			bundle, err := trace.Compile(ctx, rec.Snapshot(), "", "", 1)
			if err != nil {
				return nil, err
			}
			return map[string]string{"manifest": string(bundle.Manifest)}, nil
		case "shader.patch":
			var p shader.ShaderPatch
			if err := json.Unmarshal(payload, &p); err != nil {
				return nil, err
			}
			return true, shader.ValidatePatch(p)
		case "blueprint.apply":
			if string(payload) != bp {
				return nil, errors.New("blueprint altered in transit")
			}
			return true, nil
		}
		return map[string]string{"op": op}, ctx.Err()
	}
	s := start(t, b)
	conn, _, err := websocket.Dial(ctx, "ws"+s.URL[4:]+"/ws/events", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": []string{"Bearer " + s.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	for _, tc := range []struct {
		path, body, needle string
		notify             bool
	}{
		{"blueprint/compile", bp, "[rules.pulse]", false},
		{"blueprint/apply", bp, "true", true},
		{"trace/start", `{"window":100000000}`, "trace.start", true},
		{"trace/snapshot", "{}", "studio.pulse", false},
		{"trace/wish", `{"event":1}`, "trace-replay", false},
		{"trace/stop", "{}", "studio.pulse", true},
		{"shader/install", `{"reload":true}`, "shader.install", true},
		{"shader/inspect", "{}", "shader.inspect", false},
		{"shader/patch", patch, "true", true},
		{"shader/undo", `{"name":"studio-lab"}`, "shader.undo", true},
		{"watch/status", "{}", "watch.status", false},
		{"uia/query", `{"pid":42,"selector":"edit"}`, "uia.query", false},
		{"package/verify", `{"path":"./fixture"}`, "package.verify", false},
	} {
		path := "/api/" + tc.path + suffix
		request(t, s, "POST", path, tc.body, 401, func(r *http.Request) { r.Header.Del("Authorization") })
		request(t, s, "POST", path, tc.body, 403, func(r *http.Request) { r.Header.Set("Origin", "null") })
		request(t, s, "GET", path, "", 404)
		_, out := request(t, s, "POST", path, tc.body, 200)
		if !bytes.Contains(out, []byte(tc.needle)) {
			t.Fatalf("%s: %s", tc.path, out)
		}
		op := strings.ReplaceAll(tc.path, "/", ".")
		if op != "blueprint.compile" {
			select {
			case got := <-command:
				if got != op {
					t.Fatalf("want %s, got %s", op, got)
				}
			default:
				t.Fatal("missing dispatch", op)
			}
		}
		if tc.notify {
			_, raw, err := conn.Read(ctx)
			var event Event
			if err != nil || json.Unmarshal(raw, &event) != nil || event.Kind != "studio" || event.Name != op || event.Target != "chrome:isolated" || len(event.Data) != 0 {
				t.Fatalf("bad notification %s: %v", raw, err)
			}
		}
	}
	request(t, s, "POST", "/api/trace/start?target=missing", "{}", 502)
	request(t, s, "POST", "/api/blueprint/apply?target=other", bp, 422)
	request(t, s, "POST", "/api/blueprint/compile"+suffix, strings.Replace(bp, "bus.publish", s.Token, 1), 422)
	if len(command) != 0 {
		t.Fatal("unvalidated request reached backend")
	}
}

func TestRejectStudioCommands(t *testing.T) {
	s := start(t, testBackend())
	const path = "/api/shader/patch?target=chrome"
	request(t, s, "POST", path, "{}", 503)
	request(t, s, "POST", path, "{}", 400, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	for _, target := range []string{"", "../", "local:isolated:isolated", "local&target=other", "local&format=wasm"} {
		request(t, s, "POST", "/api/shader/patch?target="+target, "{}", 400)
	}
	for _, body := range []string{"", "[]", "null", "{}{}", "{", "{\"bad\":\"\xff\"}"} {
		request(t, s, "POST", path, body, 400)
	}
	request(t, s, "POST", path, strings.Repeat(" ", 256<<10)+"{}", 413)
	for _, op := range []string{"package/install", "watch/start", "trace/eval", "uia/action", "shader/patch/other", "blueprint/raw"} {
		request(t, s, "POST", "/api/"+op+"?target=local", "{}", 404)
	}
}
