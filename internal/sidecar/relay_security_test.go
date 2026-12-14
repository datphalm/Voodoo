package sidecar

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestRelayRedirectsAndSecrets(t *testing.T) {
	isolateStateDir(t)
	sc := startTestServer(t)
	var reached atomic.Bool
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { reached.Store(true) }))
	defer other.Close()
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, other.URL, http.StatusTemporaryRedirect)
		case "/local":
			http.Redirect(w, r, "/ok", http.StatusFound)
		case "/ok":
			if r.Header.Get("X-Voodoo-Token") != "" || r.Header.Get("Sec-WebSocket-Protocol") != "" {
				t.Error("Sidecar header forwarded")
			}
			w.Write([]byte("ok"))
		}
	}))
	defer up.Close()
	info := sc.Info()
	const secret = "sensitive-query"
	for _, tc := range []struct {
		url, method, header string
		status              int
	}{
		{up.URL + "/redirect?api_key=" + secret, "POST", "demo", 403},
		{up.URL + "/local", "GET", "demo", 200},
		{up.URL + "/ok", "GET", info.Token, 403},
		{up.URL, "CONNECT", "", 403},
		{up.URL, "TRACE", "", 403},
		{strings.Replace(up.URL, "://", "://user:"+secret+"@", 1), "GET", "", 403},
		{info.URL + "?token=" + secret, "GET", "", 403},
	} {
		data, _ := json.Marshal(map[string]any{
			"url": tc.url, "method": tc.method, "body": secret,
			"headers": map[string]string{"X-Voodoo-Token": "local", "Sec-WebSocket-Protocol": "token.local", "X-Demo": tc.header},
		})
		b := request(t, info, "POST", "/api/relay", string(data), tc.status)
		if strings.Contains(string(b), secret) || strings.Contains(string(b), info.Token) {
			t.Error("relay disclosed a secret")
		}
	}
	if reached.Load() {
		t.Error("relay followed cross-origin redirect")
	}
	for _, v := range []string{"0.0.0.0", "::", "::ffff:127.0.0.1", "224.0.0.1", "255.255.255.255", "169.254.12.1"} {
		if validateRelayIPPort(net.ParseIP(v), info.Port, info.Port, nil) == nil {
			t.Error("allowed", v)
		}
	}
}
