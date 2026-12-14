package expose_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/expose"
	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/wish"
)

// The fixture's state and undo images are ordinary files. Verify the bytes
// separately from the graph results, including after the server has stopped.
type document struct {
	mu          sync.Mutex
	path        string
	revision    uint64
	events      chan graph.Event
	subscribers sync.WaitGroup
}

func newDocument(t *testing.T) *document {
	t.Helper()
	d := &document{path: filepath.Join(t.TempDir(), "title.json"), events: make(chan graph.Event, 32)}
	if err := os.WriteFile(d.path, []byte(`"draft"`), 0600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	return d
}

func (d *document) ID() string               { return "doc" }
func (d *document) Kind() graph.ProviderKind { return graph.VDP }
func (d *document) Query(ctx context.Context, q graph.Selector) ([]graph.Node, error) {
	cell, err := d.Read(ctx, graph.CellRef{Node: "doc/title", Name: "text"})
	if err != nil {
		return nil, err
	}
	var out []graph.Node
	for _, role := range []string{"title", "private"} {
		if q.CSS != "" && q.CSS != "*" && q.CSS != role {
			continue
		}
		out = append(out, graph.Node{ID: graph.NodeID("doc/" + role), Parent: "doc/private", Kind: d.Kind(), Provider: d.ID(), Name: role, Role: role, Actions: []graph.ActionSpec{{Name: "capitalize", Reversible: true}, {Name: "erase"}}, Cells: []graph.StateCell{cell}})
	}
	return out, nil
}
func (d *document) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if ref.Node != "doc/title" || ref.Name != "text" {
		return graph.StateCell{}, os.ErrNotExist
	}
	b, err := os.ReadFile(d.path)
	return graph.StateCell{Name: "text", Value: b, Writable: true, Revision: d.revision}, err
}
func (d *document) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if w.Expected != nil && *w.Expected != d.revision {
		return graph.Effect{}, errors.New("revision conflict")
	}
	snapshot := fmt.Sprintf("%s.%d", d.path, d.revision)
	if err := os.Rename(d.path, snapshot); err != nil {
		return graph.Effect{}, err
	}
	if err := os.WriteFile(d.path, w.Value, 0600); err != nil {
		return graph.Effect{}, errors.Join(err, os.Rename(snapshot, d.path))
	}
	d.revision++
	d.events <- graph.Event{Node: w.Cell.Node, Cell: w.Cell.Name, Topic: "updated", Sequence: d.revision, Data: w.Value}
	return graph.Effect{Value: w.Value, UndoID: snapshot}, nil
}
func (d *document) Invoke(ctx context.Context, a graph.Action) (graph.Effect, error) {
	if a.Name != "capitalize" {
		return graph.Effect{}, os.ErrInvalid
	}
	ref := graph.CellRef{Node: a.Node, Name: "text"}
	cell, err := d.Read(ctx, ref)
	if err != nil {
		return graph.Effect{}, err
	}
	return d.Write(ctx, graph.Write{Cell: ref, Expected: &cell.Revision, Value: []byte(strings.ToUpper(string(cell.Value)))})
}
func (d *document) Subscribe(ctx context.Context, _ graph.Subscription) (<-chan graph.Event, error) {
	d.subscribers.Add(1)
	context.AfterFunc(ctx, d.subscribers.Done)
	return d.events, nil
}
func (d *document) Rollback(_ context.Context, id string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := os.Rename(id, d.path); err != nil {
		return err
	}
	d.revision++
	return nil
}
func (d *document) Close() error {
	d.subscribers.Wait()
	files, err := os.ReadDir(filepath.Dir(d.path))
	if err == nil && len(files) != 1 {
		return fmt.Errorf("%d undo files remain", len(files)-1)
	}
	return err
}
func (d *document) check(t *testing.T, want string) {
	t.Helper()
	b, err := os.ReadFile(d.path)
	if err != nil || string(b) != want {
		t.Fatalf("file = %s, want %s (%v)", b, want, err)
	}
}

func TestLiveGateway(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	d := newDocument(t)
	const origin = "https://local.example"
	cfg := expose.Config{Graph: d, Spec: runtime.ExposeSpec{
		Selectors: []string{"title"}, Actions: []string{"capitalize", "bus.publish", "state.write:text"}, Topics: []string{"updated", "announce"}, Origins: []string{origin},
	}, Publish: func(ctx context.Context, topic string, b json.RawMessage) error {
		d.events <- graph.Event{Topic: topic, Data: b}
		return ctx.Err()
	}}
	s, err := expose.Start(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	cfg.Spec.Selectors[0] = "*"
	if !strings.HasPrefix(s.URL(), "http://127.0.0.1:") || len(s.Token()) < 24 {
		t.Fatal("invalid session endpoint")
	}
	auth := "Bearer " + s.Token()
	client := &http.Client{Timeout: 4 * time.Second}
	request := func(path, body string, want int, edit ...func(*http.Request)) []byte {
		t.Helper()
		method := http.MethodGet
		if body != "" {
			method = http.MethodPost
		}
		r, err := http.NewRequestWithContext(ctx, method, s.URL()+path, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		r.Header.Set("Authorization", auth)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", origin)
		for _, f := range edit {
			f(r)
		}
		resp, err := client.Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want || strings.Contains(string(b), s.Token()) {
			t.Fatalf("%s: status %d, want %d (%v)", path, resp.StatusCode, want, err)
		}
		if resp.StatusCode < 300 && resp.Header.Get("Access-Control-Allow-Origin") != origin {
			t.Fatal("missing explicit CORS origin")
		}
		return b
	}
	request("/graph", "", 401, func(r *http.Request) { r.Header.Del("Authorization") })
	request("/graph?token="+s.Token(), "", 401, func(r *http.Request) { r.Header.Del("Authorization") })
	request("/openapi.json", "", 401, func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") })
	request("/graph", "", 401, func(r *http.Request) { r.Header.Add("Authorization", auth) })
	request("/graph", "", 403, func(r *http.Request) { r.Host = "rebind.example" })
	request("/graph", "", 403, func(r *http.Request) { r.Header.Set("Origin", origin+".attacker.example") })
	request("/graph", "", 403, func(r *http.Request) { r.Header.Add("Origin", "null") })
	request("/graph/query", "", 204, func(r *http.Request) {
		r.Method = "OPTIONS"
		r.Header.Del("Authorization")
		r.Header.Set("Access-Control-Request-Method", "POST")
		r.Header.Set("Access-Control-Request-Headers", "Authorization, Content-Type")
	})
	request("/graph/query", "", 403, func(r *http.Request) { r.Method = "OPTIONS"; r.Header.Set("Access-Control-Request-Method", "DELETE") })
	request("/graph/query", `{}{}`, 400)
	request("/graph/query", `{"url":"http://example.test"}`, 400)
	request("/graph/query", `{"css":"`+strings.Repeat("a", 65536)+`"}`, 413)
	request("/graph/query", `{}`, 415, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") })
	var doc struct {
		Paths   map[string]any
		OpenAPI string
	}
	if err := json.Unmarshal(request("/openapi.json", "", 200), &doc); err != nil || len(doc.Paths) != 7 || doc.OpenAPI != "3.1.0" {
		t.Fatalf("discovery: %v", err)
	}
	body := string(request("/graph?selector=*", "", 200))
	if !strings.Contains(body, `"doc/title"`) || strings.Contains(body, "private") || strings.Contains(body, "erase") {
		t.Fatal(body)
	}
	if string(request("/graph/query", `{"css":"private"}`, 200)) != "[]" {
		t.Fatal("projection widened")
	}
	request("/state/read", `{"node":"doc/private","name":"text"}`, 403)
	request("/state/write", `{"cell":{"node":"doc/title","name":"other"},"value":"unsafe"}`, 403)
	request("/actions/invoke", `{"node":"doc/title","name":"erase"}`, 403)
	request("/bus/publish", `{"topic":"private","data":1}`, 403)
	url := "ws" + strings.TrimPrefix(s.URL(), "http") + "/events"
	for _, test := range []struct {
		token, origin string
		want          int
	}{{"", origin, 401}, {auth, "https://fake.example", 403}} {
		conn, resp, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {test.token}, "Origin": {test.origin}}})
		if err == nil || resp == nil || resp.StatusCode != test.want {
			if conn != nil {
				conn.CloseNow()
			}
			t.Fatalf("WS accepted disallowed client (want %d)", test.want)
		}
	}
	conn, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {auth}, "Origin": {origin}}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	d.events <- graph.Event{Node: "doc/private", Topic: "updated", Data: []byte(`"hidden"`)}
	d.events <- graph.Event{Topic: "secret"}
	d.events <- graph.Event{Topic: "updated", Data: []byte("42"), Diff: &graph.GraphDiff{
		Added: []graph.Node{{ID: "doc/title"}, {ID: "doc/private"}}, Removed: []graph.NodeID{"doc/secret"},
	}}
	_, frame, err := conn.Read(ctx)
	if err != nil || !strings.Contains(string(frame), "doc/title") || strings.Contains(string(frame), "private") || strings.Contains(string(frame), "secret") || strings.Contains(string(frame), "erase") || strings.Contains(string(frame), "data") {
		t.Fatalf("unfiltered graph update %s, %v", frame, err)
	}
	readEvent := func(topic, value string) {
		t.Helper()
		var ev graph.Event
		_, raw, err := conn.Read(ctx)
		if err != nil || json.Unmarshal(raw, &ev) != nil || ev.Topic != topic || string(ev.Data) != value {
			t.Fatalf("event %q, %v", raw, err)
		}
	}
	b := request("/actions/invoke", `{"node":"doc/title","name":"capitalize"}`, 200)
	if string(b) != `{"value":"DRAFT"}` {
		t.Fatalf("action result %q", b)
	}
	readEvent("updated", `"DRAFT"`)
	d.check(t, `"DRAFT"`)
	request("/state/write", `{"cell":{"node":"doc/title","name":"text"},"value":"published","expected":1}`, 200)
	readEvent("updated", `"published"`)
	d.check(t, `"published"`)
	if !strings.Contains(string(request("/state/read", `{"node":"doc/title","name":"text"}`, 200)), `"value":"published"`) {
		t.Fatal("wrong state")
	}
	request("/bus/publish", `{"topic":"announce","data":{"done":true}}`, 200)
	readEvent("announce", `{"done":true}`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	d.check(t, `"draft"`)
	if _, _, err := conn.Read(ctx); err == nil {
		t.Fatal("WS still connected")
	}
	ln, err := net.Listen("tcp4", strings.TrimPrefix(s.URL(), "http://"))
	if err != nil {
		t.Fatal("port still in use", err)
	}
	ln.Close()
}

func TestOriginAndShutdown(t *testing.T) {
	d := newDocument(t)
	for _, origin := range []string{"*", "null", "https://*.example", "http://user@site", "https://site/", "http://site:0", "http://site:65536", "https://site#fragment"} {
		if srv, err := expose.Start(t.Context(), expose.Config{Graph: d, Spec: runtime.ExposeSpec{Origins: []string{origin}}}); err == nil {
			srv.Close()
			t.Errorf("accepted origin %q", origin)
		}
	}
	if srv, err := expose.Start(t.Context(), expose.Config{Graph: d, Token: "weak"}); err == nil {
		srv.Close()
		t.Fatal("accepted weak bearer token")
	}
	for range 10 {
		ctx, cancel := context.WithCancel(t.Context())
		s, err := expose.Start(ctx, expose.Config{Graph: d})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		cancel()
		select {
		case <-s.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("shutdown stalled")
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestWishLiveDocument(t *testing.T) {
	d := newDocument(t)
	for _, spec := range []wish.Spec{
		{ID: "title-case", Target: "doc", Selector: "title", Action: "graph.invoke", Name: "capitalize"},
		{ID: "title-write", Target: "doc", Selector: "title", Action: "graph.write", Name: "text", Value: []byte(`"hello"`), Expect: []byte(`"draft"`)},
	} {
		b, err := wish.Compile(t.Context(), spec, d)
		if err != nil {
			t.Fatal(err)
		}
		out := t.TempDir()
		if err = b.Write(out); err != nil {
			t.Fatal(err)
		}
		if err = b.Write(out); !os.IsExist(err) {
			t.Fatal("replaced existing manifest")
		}
		loaded, err := modpkg.Load(t.Context(), out, nil)
		if err != nil || loaded.Manifest.Mod.ID != spec.ID || loaded.EntryPath != "" {
			t.Fatal("manifest load failed", err)
		}
		manifest, err := os.ReadFile(loaded.ManifestPath)
		if err != nil {
			t.Fatal(err)
		}
		if err = wish.Verify(t.Context(), manifest, d, nil); err != nil {
			t.Fatal(err)
		}
		select {
		case ev := <-d.events:
			if string(ev.Data) != `"DRAFT"` && string(ev.Data) != `"hello"` {
				t.Errorf("wrong applied value: %s", ev.Data)
			}
		default:
			t.Fatal("verification did not mutate target")
		}
		d.check(t, `"draft"`)
	}
}

func TestGatewayRequestBoundaries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := expose.Start(ctx, expose.Config{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := expose.Start(t.Context(), expose.Config{}); err == nil {
		t.Fatal("no provider")
	}
	d := newDocument(t)
	for _, filter := range [][]string{make([]string, 65), {"title\r\n"}, {" title"}, {strings.Repeat("a", 1025)}} {
		if srv, err := expose.Start(t.Context(), expose.Config{Graph: d, Spec: runtime.ExposeSpec{Selectors: filter}}); err == nil {
			srv.Close()
			t.Fatal("unsafe filter")
		}
	}
	s, err := expose.Start(t.Context(), expose.Config{Graph: d})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	for _, tc := range []struct {
		method, path string
		status       int
	}{{"GET", "/unknown", 404}, {"POST", "/graph", 405}, {"OPTIONS", "/state/write", 403}, {"GET", "/events", 426}} {
		req, err := http.NewRequestWithContext(t.Context(), tc.method, s.URL()+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+s.Token())
		req.Header.Set("Origin", s.URL())
		req.Header.Set("Access-Control-Request-Method", "POST")
		req.Header.Set("Access-Control-Request-Headers", "Authorization,X-Other")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.status || tc.status == 405 && res.Header.Get("Allow") != "GET" {
			t.Fatalf("%s status=%d", tc.path, res.StatusCode)
		}
	}
}
