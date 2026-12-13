package cdp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/runtime"
	"voodoo/internal/target"
)

func TestBoundedRewrite(t *testing.T) {
	for _, rx := range []*regexp.Regexp{nil, regexp.MustCompile("a+")} {
		r := target.Intercept{ReplaceFrom: "a", ReplaceTo: "b", Regex: rx != nil}
		if got, err := runtime.RewriteBody([]byte("a,a"), r, rx); err != nil || string(got) != "b,b" {
			t.Error(got)
		}
		r.ReplaceTo = strings.Repeat("x", 1<<15)
		if _, err := runtime.RewriteBody(bytes.Repeat([]byte("a,"), 400), r, rx); err == nil {
			t.Fatal("rewrite exceeded cap")
		}
	}
}

func TestBrowserBundleNeverHasCapability(t *testing.T) {
	if _, err := Bundle(t.Context(), target.App{Kind: target.KindChromium}, "fixture.js", nil, false); err == nil {
		t.Fatal("persistent browser bundle accepted")
	}
	cfg := bundleConfig{App: "chrome", Browser: true, Tab: "browser-target-id", Sidecar: &bundleSidecar{URL: "http://127.0.0.1:17890", Token: "sensitive-capability"}}
	b := buildBundle("fixture.js", "void 0;", "rev", cfg)
	for _, value := range []string{cfg.Tab, cfg.Sidecar.URL, cfg.Sidecar.Token, ".inner" + "HTML", ".outer" + "HTML", ".insertAdjacent" + "HTML"} {
		if strings.Contains(b, value) {
			t.Errorf("unexpected %q in browser bundle", value)
		}
	}
}

func TestFetchBackpressureAndDetach(t *testing.T) {
	ctx, stop := context.WithTimeout(t.Context(), 8*time.Second)
	defer stop()
	peer := make(chan *websocket.Conn, 1)
	done := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.CloseNow()
		peer <- c
		<-done
	}))
	defer srv.Close()
	defer close(done)
	url := "ws" + strings.TrimPrefix(srv.URL, "http")
	client, err := DialCDP(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	conn := <-peer
	defer conn.CloseNow()
	live, cancel := context.WithCancel(ctx)
	defer cancel()
	ls := &liveSession{client: client, ctx: live, cancel: cancel, tabID: "tab", pages: map[string]*attachedPage{"tab": {SessionID: "gone"}}}
	ls.fetch, err = newInterceptor(ls, []target.Intercept{{URL: "https://example.test/*", ResourceType: "Fetch", Stage: "Response", ReplaceFrom: "old", ReplaceTo: "new"}}, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, sid := range []string{"gone", "a", "b"} {
		ls.fetch.sessions.Store(sid, struct{}{})
	}
	client.live.Store(ls)
	for range cap(client.events) {
		client.events <- CDPEvent{}
	}
	send := func(msg string) {
		t.Helper()
		if err := conn.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	type call struct {
		ID                int64
		SessionID, Method string
		Params            struct{ RequestID string }
	}
	read := func() call {
		t.Helper()
		var q call
		_, raw, err := conn.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &q); err != nil {
			t.Fatal(err)
		}
		return q
	}
	pause := func(id, code int, headers string) {
		send(fmt.Sprintf(`{"sessionId":"a","method":"Fetch.requestPaused","params":{"requestId":"%d","request":{"url":"https://example.test/item","method":"GET"},"resourceType":"Fetch","responseStatusCode":%d,"responseHeaders":%s}}`, id, code, headers))
	}
	start := time.Now()
	pause(0, 302, "[]")
	pause(1, 200, `[{"name":"Content-Length","value":"10485761"}]`)
	const n = 192
	for i := 2; i < n; i++ {
		pause(i, 200, "[]")
	}
	resumed := make(map[string]bool)
	reads := 0
	for len(resumed) < n {
		q := read()
		id := q.Params.RequestID
		switch q.Method {
		case "Fetch.getResponseBody":
			if id == "0" || id == "1" {
				t.Fatalf("read redirect or oversized body %s", id)
			}
			reads++ // Withhold replies to saturate workers and queue.
		case "Fetch.continueRequest":
			if resumed[id] {
				t.Fatalf("double resume %s", id)
			}
			resumed[id] = true
		default:
			t.Fatal(q)
		}
	}
	if reads == 0 || time.Since(start) > pauseTimeout+time.Second {
		t.Fatalf("read %d bodies, resumed %d in %s", reads, len(resumed), time.Since(start))
	}
	pause(n, 200, "[]")
	if q := read(); q.Method != "Fetch.getResponseBody" {
		t.Fatal(q)
	}
	send(`{"method":"Target.detachedFromTarget","params":{"sessionId":"gone"}}`)
	select {
	case <-live.Done():
	case <-time.After(time.Second):
		t.Fatal("lost detach event")
	}
	closed := make(chan struct{})
	go func() { ls.Close(); close(closed) }()
	disabled := map[string]bool{}
	for len(disabled) < 2 {
		q := read()
		switch q.Method {
		case "Fetch.continueRequest":
		case "Fetch.disable":
			if q.SessionID == "gone" {
				t.Fatal("stale session")
			}
			disabled[q.SessionID] = true
			if len(disabled) > 1 {
				send(fmt.Sprintf(`{"id":%d,"result":{}}`, q.ID))
			}
		default:
			t.Fatal(q)
		}
	}
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("shutdown stalled")
	}
	client.mu.Lock()
	defer client.mu.Unlock()
	if len(client.pending) != 0 {
		t.Fatal("pending CDP calls survived shutdown")
	}
}

func TestFlagValue(t *testing.T) {
	for _, cmd := range []string{"app.exe https://host/?--user-data-dir=bad", `app.exe "https://host/ --user-data-dir=bad"`, `app.exe -- --user-data-dir=fake`, `app.exe --user-data-dir=fake --user-data-dir=real`} {
		if v := FlagValue(cmd, "--user-data-dir="); v != "" {
			t.Fatal(cmd, v)
		}
	}
	for _, cmd := range []string{`app.exe "--user-data-dir=C:\Test App" --next`, `app.exe --user-data-dir="C:\Test App"`} {
		if got := FlagValue(cmd, "--user-data-dir="); got != `C:\Test App` {
			t.Errorf("profile = %q", got)
		}
	}
}
