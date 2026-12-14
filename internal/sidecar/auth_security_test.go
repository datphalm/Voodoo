package sidecar

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/target"
)

func TestPageCredentialsAndOrigins(t *testing.T) {
	t.Setenv("VOODOO_SIDECAR_ORIGINS", "*,https://*.test, https://desktop.test, https://bad.test/path")
	s := startTestServer(t)
	info := s.Info()
	const good = "app://obsidian.md"
	const bad = "https://untrusted.test"
	custom := http.Header{"X-Voodoo-Token": {info.Token}}
	for _, tc := range []struct {
		method, path, host string
		h                  http.Header
		want               int
	}{
		{"GET", "/api/status", "untrusted.test", custom, 403},
		{"GET", "/api/status", "localhost", custom, 403},
		{"GET", info.URL + "/api/status", "", custom, 403},
		{"GET", "/api//status?token=" + info.Token, "", nil, 403},
		{"GET", "/api/status?token=" + info.Token, "", nil, 401},
		{"GET", "/api/status?to%6ben=" + info.Token, "", custom, 401},
		{"GET", "/api/status", "", http.Header{"Authorization": {"Bearer " + info.Token, "Bearer " + info.Token}}, 401},
		{"GET", "/api/status", "", http.Header{"X-Voodoo-Token": {info.Token, ""}}, 401},
		{"GET", "/api/status", "", http.Header{"X-Voodoo-Token": {info.Token}, "Authorization": {"Bearer " + info.Token}}, 401},
		{"GET", "/api/status", "", http.Header{"X-Voodoo-Token": {info.Token}, "Origin": {good, bad}}, 403},
		{"GET", "/api/status", "", http.Header{"X-Voodoo-Token": {info.Token}, "Origin": {bad}}, 403},
		{"GET", "/api/status", "", http.Header{"X-Voodoo-Token": {info.Token}, "Sec-Fetch-Site": {"cross-site"}}, 403},
		{"GET", "/api/status", "", http.Header{"Authorization": {"Bearer " + info.Token}, "Origin": {good}}, 401},
		{"POST", "/api/bus?token=" + info.Token, "", http.Header{"Origin": {"null"}, "Content-Type": {"text/plain"}}, 401},
		{"POST", "/api/stop", "", http.Header{"Origin": {good}, "X-Voodoo-Token": {info.Token}}, 403},
		{"OPTIONS", "/api/bus", "", http.Header{"Origin": {bad}}, 403},
		{"OPTIONS", "/api/bus", "", http.Header{"Origin": {"https://bad.test"}}, 403},
		{"OPTIONS", "/api/bus", "", http.Header{"Origin": {"https://discord.com.untrusted.test"}}, 403},
		{"OPTIONS", "/api/bus", "", http.Header{"Origin": {good}}, 204},
		{"GET", "/api/status", "", http.Header{"Origin": {"https://desktop.test"}, "X-Voodoo-Token": {info.Token}}, 200},
		{"GET", "/api/status", "", http.Header{"Origin": {good}, "X-Voodoo-Token": {info.Token}}, 200},
	} {
		r := httptest.NewRequest(tc.method, tc.path, strings.NewReader(`{"topic":"guard"}`))
		r.Host = info.Addr
		if tc.host != "" {
			r.Host = tc.host
		}
		r.Header = tc.h.Clone()
		w := httptest.NewRecorder()
		s.httpSrv.Handler.ServeHTTP(w, r)
		if w.Code != tc.want || w.Header().Get("Location") != "" || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), info.Token) {
			t.Errorf("%s %s wanted %d got %d", tc.method, r.URL.Path, tc.want, w.Code)
		}
		o := w.Header().Get("Access-Control-Allow-Origin")
		if tc.want == 403 && o != "" || tc.want < 300 && o != r.Header.Get("Origin") || o == "*" {
			t.Errorf("unexpected CORS %q for status %d", o, tc.want)
		}
	}
}

func TestPageWebSocketProtocol(t *testing.T) {
	s := startTestServer(t)
	info := s.Info()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const good = "vscode-file://vscode-app"
	protocols := []string{pageProtocol, "token." + info.Token}
	for _, tc := range []struct {
		host, origin, suffix string
		protocols            []string
		want                 int
	}{
		{"untrusted.test", good, "", protocols, 403},
		{"", "https://untrusted.test", "", protocols, 403},
		{"", good, "", nil, 401},
		{"", good, "?token=" + info.Token, nil, 401},
		{"", "null", "?token=" + info.Token, nil, 401},
		{"", good, "?token=" + info.Token, protocols, 401},
		{"", good, "", []string{pageProtocol, "token.wrong"}, 401},
		{"", good, "", append(protocols, "more"), 401},
		{"", good, "", protocols, 101},
		{"", "null", "", protocols, 101},
		{"", "https://discord.com", "", protocols, 101},
		{"", "app://obsidian.md", "", protocols, 101},
	} {
		for _, route := range []string{"/ws/bus", "/ws/room/demo"} {
			c, resp, err := websocket.Dial(ctx, info.WSURL+route+tc.suffix, &websocket.DialOptions{
				Host: tc.host, HTTPHeader: http.Header{"Origin": {tc.origin}}, Subprotocols: tc.protocols,
			})
			if c != nil {
				c.CloseNow()
			}
			if resp == nil || resp.StatusCode != tc.want || (err == nil) != (tc.want == 101) {
				t.Fatalf("%s %s wanted %d: %v", route, tc.origin, tc.want, err)
			}
			p := resp.Header.Get("Sec-WebSocket-Protocol")
			if strings.Contains(p, info.Token) || tc.want == 101 && p != pageProtocol {
				t.Fatal("secret or invalid subprotocol returned")
			}
		}
	}
}

func TestControlSecretErrorAndReadOnlyProbe(t *testing.T) {
	isolateStateDir(t)
	s, err := StartServer(Config{DataDir: target.DataDir(), Control: func(s *Server) Control {
		return Control{Run: func(context.Context, string, json.RawMessage) (any, error) {
			return nil, errors.New(s.info.Token + " " + s.info.ControlToken)
		}}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	info := s.Info()
	if _, err := Call(t.Context(), &info, "test", nil); err == nil || strings.Contains(err.Error(), info.Token) || strings.Contains(err.Error(), info.ControlToken) {
		t.Fatal("control failure disclosed credentials or unexpectedly succeeded")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(target.DataDir(), infoFile)
	b, _ := json.Marshal(info)
	if err := target.AtomicWriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
	if info, st := Active(t.Context()); info != nil || st != nil {
		t.Fatal("unexpected live sidecar")
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, b) {
		t.Fatal("stale probe changed metadata")
	}
}
