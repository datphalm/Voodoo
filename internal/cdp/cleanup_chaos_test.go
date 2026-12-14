package cdp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/target"
)

func TestKeeperRequestBoundary(t *testing.T) {
	const addr, token = "127.0.0.1:13001", "fixture"
	request := func(path string) *http.Request {
		r := httptest.NewRequest(http.MethodPost, path, nil)
		r.Host = addr
		r.Header.Set("X-Voodoo-Token", token)
		return r
	}
	for _, path := range []string{"/undo", "/intercepts?action=list&name="} {
		if !keeperRequestAllowed(request(path), addr, token) {
			t.Fatalf("rejected native request %q", path)
		}
	}
	for _, path := range []string{"http://" + addr + "/undo", "/undo?token=fixture", "/intercepts?action=list&name=x&name=y", "/intercepts?action=list&token=fixture"} {
		if keeperRequestAllowed(request(path), addr, token) {
			t.Fatalf("accepted unexpected request form %q", path)
		}
	}
	for _, mutate := range []func(*http.Request){
		func(r *http.Request) { r.Host = "other.invalid" },
		func(r *http.Request) { r.Header.Set("Origin", "") },
		func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") },
		func(r *http.Request) { r.Header.Add("X-Voodoo-Token", token) },
		func(r *http.Request) { r.ContentLength = -1 },
	} {
		r := request("/undo")
		mutate(r)
		if keeperRequestAllowed(r, addr, token) {
			t.Fatal("accepted ambiguous keeper command")
		}
	}
}

// Simulate an evaluation that reached the renderer but lost its reply.
// The session must stop admitting workers, unwind the script while still
// connected and only then detach. No real browser or page is involved.
func TestUndoDuringPageAttach(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	started := make(chan struct{})
	done := make(chan []string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var events []string
		defer func() { done <- events }()
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		for {
			_, raw, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID     int64
				Method string
				Params struct{ Expression, Identifier string }
			}
			if json.Unmarshal(raw, &req) != nil {
				return
			}
			result := map[string]any{}
			switch req.Method {
			case "Target.attachToTarget":
				result["sessionId"] = "session"
			case "Page.addScriptToEvaluateOnNewDocument":
				result["identifier"] = "script"
			case "Runtime.evaluate":
				if req.Params.Expression == "fixture" {
					events = append(events, "started")
					close(started)
					continue
				}
				if req.Params.Expression == ownedTeardown("owned") {
					events = append(events, "undo")
				}
			case "Page.removeScriptToEvaluateOnNewDocument":
				if req.Params.Identifier == "script" {
					events = append(events, "remove")
				}
			case "Target.detachFromTarget":
				events = append(events, "detach")
			}
			reply, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
			if conn.Write(ctx, websocket.MessageText, reply) != nil {
				return
			}
		}
	}))
	defer srv.Close()
	ls, err := startLiveSession(ctx, keeperConfig{WSURL: "ws" + strings.TrimPrefix(srv.URL, "http"), Browser: true}, "fixture", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ls.Close()
	ls.owner = "owned"
	ls.considerTarget(target.CDPTarget{ID: "fixture", Type: "page", URL: "https://example.invalid"})
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	ls.finish(true)
	if _, err := ls.Reload(ctx, "later"); err == nil {
		t.Fatal("admitted reload during shutdown")
	}
	ls.considerTarget(target.CDPTarget{ID: "late", Type: "page", URL: "https://example.invalid"})
	if len(ls.attaching) != 0 || ls.partial.Load() {
		t.Fatal("unfinished rollback")
	}
	select {
	case got := <-done:
		if !slices.Equal(got, []string{"started", "remove", "undo", "detach"}) {
			t.Fatal(got)
		}
	case <-ctx.Done():
		t.Fatal("CDP socket was not closed", ctx.Err())
	}
}
