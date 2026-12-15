// This server accepts only loopback TLS and lives for the lifetime of the
// driver's private stdin. The key and the self-signed leaf stay in memory.
package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

const maxBody = 8192

func identity() (*tls.Config, string, error) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, "", err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, "", err
	}
	now := time.Now()
	leaf := &x509.Certificate{
		SerialNumber: serial, Subject: pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		NotBefore:   now.Add(-time.Minute), NotAfter: now.Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, leaf, &key.PublicKey, key)
	if err != nil {
		return nil, "", err
	}
	digest := sha256.Sum256(der)
	cfg := &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		MinVersion:   tls.VersionTLS12, MaxVersion: tls.VersionTLS13,
		SessionTicketsDisabled: true, NextProtos: []string{"h2", "http/1.1"},
	}
	return cfg, hex.EncodeToString(digest[:]), nil
}

// Counting the underlying TCP transport lets us include hijacked WebSockets
// in both the active total and forced shutdown when the parent goes away.
type listener struct {
	net.Listener
	mu       sync.Mutex
	accepted uint64
	open     map[*trackedConn]bool
}
type trackedConn struct {
	net.Conn
	owner *listener
}

func (l *listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tc := &trackedConn{c, l}
	l.mu.Lock()
	l.accepted++
	l.open[tc] = true
	l.mu.Unlock()
	return tc, nil
}

func (c *trackedConn) Close() error {
	err := c.Conn.Close()
	c.owner.mu.Lock()
	delete(c.owner.open, c)
	c.owner.mu.Unlock()
	return err
}

func (l *listener) closeSockets() {
	l.mu.Lock()
	remaining := make([]*trackedConn, 0, len(l.open))
	for c := range l.open {
		remaining = append(remaining, c)
	}
	l.mu.Unlock()
	for _, c := range remaining {
		_ = c.Close()
	}
}

type echo struct {
	http, chunked, h2, ws, binaryWS atomic.Uint64
}

func objectBody(b []byte) bool {
	v := jsontext.Value(b)
	return len(b) <= maxBody && v.Kind() == '{' && v.IsValid()
}

func (e *echo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h2 := r.ProtoMajor == 2 && r.TLS != nil && r.TLS.NegotiatedProtocol == "h2" && r.TLS.Version == tls.VersionTLS13
	if r.TLS == nil || (!h2 && r.Proto != "HTTP/1.1") || r.Header.Get("Origin") != "" {
		http.Error(w, "loopback TLS client required", http.StatusBadRequest)
		return
	}
	switch {
	case r.Method == "POST" && r.URL.RequestURI() == "/echo":
		// net/http has already decoded HTTP/1.1 chunks. HTTP/2 can omit
		// Content-Length, so bound the actual body in every framing mode.
		chunked := !h2 && len(r.TransferEncoding) == 1 && r.TransferEncoding[0] == "chunked" && r.ContentLength == -1
		sized := len(r.TransferEncoding) == 0 && r.ContentLength > 0 && r.ContentLength <= maxBody
		streamed := h2 && len(r.TransferEncoding) == 0 && r.ContentLength == -1
		if !chunked && !sized && !streamed {
			http.Error(w, "expected a bounded echo request", http.StatusBadRequest)
			return
		}
		controller := http.NewResponseController(w)
		if err := controller.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
			return
		}
		b, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		if err := controller.SetReadDeadline(time.Time{}); err != nil {
			return
		}
		if err != nil || sized && int64(len(b)) != r.ContentLength || len(r.Trailer) != 0 || !objectBody(b) {
			http.Error(w, "expected one JSON object", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Length", strconv.Itoa(len(b)))
		if h2 {
			e.h2.Add(1)
		} else {
			e.http.Add(1)
			if chunked {
				e.chunked.Add(1)
			}
		}
		_, _ = w.Write(b)
	case !h2 && r.Method == "GET" && r.URL.RequestURI() == "/ws":
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.CloseNow()
		conn.SetReadLimit(maxBody)
		// The HTTP request context is no longer reliable after Hijack. Socket
		// closure on driver EOF interrupts an idle WebSocket read directly.
		for {
			typ, b, err := conn.Read(context.Background())
			if err != nil || (typ != websocket.MessageText && typ != websocket.MessageBinary) || !objectBody(b) {
				return
			}
			e.ws.Add(1)
			if typ == websocket.MessageBinary {
				e.binaryWS.Add(1)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			err = conn.Write(ctx, typ, b)
			cancel()
			if err != nil {
				return
			}
		}
	default:
		http.NotFound(w, r)
	}
}

func run() error {
	if len(os.Args) != 1 {
		return errors.New("unexpected fixture arguments")
	}
	config, pin, err := identity()
	if err != nil {
		return err
	}
	tcp, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return err
	}
	sockets := &listener{Listener: tcp, open: make(map[*trackedConn]bool)}
	port := tcp.Addr().(*net.TCPAddr).Port
	handler := &echo{}
	// A driver may pause between establishing TLS and sending its first
	// application header. WriteTimeout bounds the handshake and each response.
	// The handler applies a body deadline only while consuming an actual POST.
	server := &http.Server{Handler: handler, ReadHeaderTimeout: -1, ReadTimeout: -1,
		WriteTimeout: 5 * time.Second, IdleTimeout: -1, MaxHeaderBytes: 8192}
	done := make(chan error, 1)
	go func() { done <- server.Serve(tls.NewListener(sockets, config)) }()
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64), 256)
	out := json.NewEncoder(os.Stdout)
	for scanner.Scan() {
		if scanner.Text() != "status" {
			if err = out.Encode(map[string]string{"error": "expected status"}); err != nil {
				break
			}
			continue
		}
		sockets.mu.Lock()
		count, active := sockets.accepted, len(sockets.open)
		sockets.mu.Unlock()
		err = out.Encode(map[string]any{
			"pid": os.Getpid(), "port": port, "thumbprint": pin,
			"connections": count, "active": active, "http": handler.http.Load(), "ws": handler.ws.Load(),
			"h2": handler.h2.Load(), "chunked": handler.chunked.Load(), "binaryWS": handler.binaryWS.Load(),
		})
		if err != nil {
			break
		}
	}
	closeErr := server.Close()
	serveErr := <-done
	sockets.closeSockets()
	if errors.Is(serveErr, http.ErrServerClosed) {
		serveErr = nil
	}
	return errors.Join(err, scanner.Err(), closeErr, serveErr)
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
