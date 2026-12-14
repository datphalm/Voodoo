package sidecar

import (
	"crypto/subtle"
	"net/http"
	"net/url"
	"path"
	"strings"

	"github.com/coder/websocket"
)

const pageProtocol = "voodoo.v1"

// Desktop renderers can have an HTTPS origin, a registered Electron scheme
// or an opaque origin (local file and the generated clone shell). An origin
// never substitutes for a capability. Web tabs get no Sidecar credentials.
func pageOrigins(extra string) map[string]bool {
	origins := map[string]bool{
		"app://obsidian.md": true, "vscode-file://vscode-app": true,
		"https://discord.com": true, "https://ptb.discord.com": true,
		"https://canary.discord.com": true, "file://": true, "null": true,
	}
	for value := range strings.SplitSeq(extra, ",") {
		value = strings.TrimSpace(value)
		u, err := url.Parse(value)
		if err == nil && u.Scheme != "" && u.Hostname() != "" && !strings.ContainsAny(value, "*?%#") && value == u.Scheme+"://"+u.Host {
			origins[value] = true
		}
	}
	return origins
}

// Check before ServeMux can redirect noncanonical paths with their query.
func (s *Server) localRequests(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		if r.Host != s.info.Addr || r.URL.IsAbs() || r.URL.Host != "" || r.URL.User != nil || path.Clean(r.URL.Path) != r.URL.Path {
			writeError(w, http.StatusForbidden, "expected a direct loopback request")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) withAuthAndCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		origins := r.Header.Values("Origin")
		h := w.Header()
		h.Add("Vary", "Origin")
		if len(origins) != 0 {
			if len(origins) != 1 || (origin != s.info.URL && !s.origins[origin]) || r.URL.Path == "/api/stop" {
				writeError(w, http.StatusForbidden, "forbidden origin")
				return
			}
			h.Set("Access-Control-Allow-Origin", origin)
		} else if hasFetchMetadata(r) {
			writeError(w, http.StatusForbidden, "missing browser origin")
			return
		}
		if r.Method == http.MethodOptions {
			h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			h.Set("Access-Control-Allow-Headers", "X-Voodoo-Token, Content-Type")
			h.Set("Access-Control-Allow-Private-Network", "true")
			h.Set("Access-Control-Max-Age", "600")
			w.WriteHeader(http.StatusNoContent)
			return
		}
		tok := pageToken(r, origin != "")
		if tok == "" || subtle.ConstantTimeCompare([]byte(tok), []byte(s.info.Token)) != 1 {
			writeError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func hasFetchMetadata(r *http.Request) bool {
	for name := range r.Header {
		if strings.HasPrefix(name, "Sec-Fetch-") {
			return true
		}
	}
	return false
}

func pageToken(r *http.Request, browser bool) string {
	q, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return ""
	}
	custom, bearer := r.Header.Values("X-Voodoo-Token"), r.Header.Values("Authorization")
	protocol := r.Header.Values("Sec-WebSocket-Protocol")
	ws := strings.HasPrefix(r.URL.Path, "/ws/") && strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
	// Preserve old native room and bus clients. Browser capabilities are
	// never accepted in URLs, even alongside valid header credentials.
	if tokens, ok := q["token"]; ok {
		if !browser && ws && len(tokens) == 1 && len(custom)+len(bearer)+len(protocol) == 0 {
			return tokens[0]
		}
		return ""
	}
	if len(protocol) != 0 {
		if !ws || len(protocol) != 1 || len(custom)+len(bearer) != 0 {
			return ""
		}
		name, auth, ok := strings.Cut(protocol[0], ",")
		token, found := strings.CutPrefix(strings.TrimSpace(auth), "token.")
		if ok && found && strings.TrimSpace(name) == pageProtocol && !strings.Contains(token, ",") {
			return token
		}
		return ""
	}
	if browser && ws || len(custom)+len(bearer) != 1 {
		return ""
	}
	if len(custom) == 1 {
		return strings.TrimSpace(custom[0])
	}
	if !browser && len(bearer[0]) > 7 && strings.EqualFold(bearer[0][:7], "Bearer ") {
		return strings.TrimSpace(bearer[0][7:])
	}
	return ""
}

func acceptPageSocket(w http.ResponseWriter, r *http.Request) (*websocket.Conn, error) {
	// withAuthAndCORS already matched the full origin and capability.
	// Opaque and file origins have no host for the library to match.
	origin := r.Header.Get("Origin")
	return websocket.Accept(w, r, &websocket.AcceptOptions{
		Subprotocols:       []string{pageProtocol},
		OriginPatterns:     []string{origin},
		InsecureSkipVerify: origin == "null" || origin == "file://",
	})
}
