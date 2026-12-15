package main

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
)

func startH2Peer(t *testing.T, enableH2 bool, handler http.HandlerFunc) (int, string, *h2Client) {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	addr := server.Listener.Addr().(*net.TCPAddr)
	if addr.IP.String() != "127.0.0.1" {
		server.Listener.Close()
		t.Fatal("test requires IPv4 loopback")
	}
	server.EnableHTTP2 = enableH2
	server.StartTLS()
	t.Cleanup(server.Close)
	digest := sha256.Sum256(server.Certificate().Raw)
	var client h2Client
	t.Cleanup(func() {
		if err := client.close(); err != nil {
			t.Error(err)
		}
	})
	return addr.Port, hex.EncodeToString(digest[:]), &client
}

// Exercise real TLS handshakes and a redirect on an ephemeral loopback
// server. A mismatched pin or missing ALPN must fail before the handler runs.
func TestHTTP2Transport(t *testing.T) {
	for _, enableH2 := range []bool{false, true} {
		var calls atomic.Int32
		port, pin, client := startH2Peer(t, enableH2, func(w http.ResponseWriter, r *http.Request) {
			calls.Add(1)
			if r.ProtoMajor != 2 || r.TLS.Version != tls.VersionTLS13 || r.Method != "POST" || r.URL.Path != "/echo" {
				t.Error("unexpected HTTP/2 fixture request")
			}
			if _, err := io.Copy(io.Discard, r.Body); err != nil {
				t.Error(err)
			}
			w.Header().Set("Location", "/forbidden")
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusTemporaryRedirect)
			_, _ = io.WriteString(w, "{}")
		})
		if enableH2 {
			digest, err := hex.DecodeString(pin)
			if err != nil {
				t.Fatal(err)
			}
			digest[0] ^= 1
			if _, err := client.exchange(port, hex.EncodeToString(digest), "{}", nil); !errors.Is(err, errH2Pin) || calls.Load() != 0 {
				t.Fatalf("pin mismatch did not fail before first HTTP write: %v", err)
			}
		}
		if _, err := client.exchange(port, pin, "{}", nil); err == nil || client.conn != nil {
			t.Fatal("accepted redirect or missing ALPN")
		}
		if (!enableH2 && calls.Load() != 0) || (enableH2 && calls.Load() != 1) {
			t.Fatalf("unexpected HTTP write count, h2=%t requests=%d", enableH2, calls.Load())
		}
	}
}

func TestHTTP2StreamReset(t *testing.T) {
	var calls atomic.Int32
	port, pin, client := startH2Peer(t, true, func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		body, err := io.ReadAll(io.LimitReader(r.Body, maxJSONBody+1))
		if err != nil || !validBody(body) {
			t.Error("invalid request")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(body)))
		if _, err := w.Write(body[:1]); err != nil {
			t.Error(err)
			return
		}
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Error(err)
			return
		}
		if n == 2 {
			// The HTTP server turns this into RST_STREAM after the first DATA.
			panic(http.ErrAbortHandler)
		}
		if _, err := w.Write(body[1:]); err != nil {
			t.Error(err)
		}
	})
	for i, body := range []string{`{"before":true}`, `{"interrupt":true}`, `{"after":true}`} {
		got, err := client.exchange(port, pin, body, nil)
		if calls.Load() != int32(i+1) {
			t.Fatal("lost or retried POST")
		}
		if i == 1 {
			if err == nil || client.conn != nil || got != nil {
				t.Fatal("incomplete DATA accepted or connection retained")
			}
			continue
		}
		if err != nil || got["streamID"] != uint32(1) || got["received"] != body {
			t.Fatalf("incorrect echo on request %d: %v", i+1, err)
		}
		frames, ok := got["responseFrames"].([]h2Frame)
		if !ok || len(frames) < 3 || frames[1].Type != "DATA" || frames[1].Length != 1 || frames[1].Flags != 0 || frames[len(frames)-1].Flags != 1 {
			t.Fatalf("unexpected split DATA observations: %+v", frames)
		}
	}
}
