package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/http"
	"strconv"
	"sync"
	"time"

	sdk "voodoo/sdk/vdp/go"
)

// One authenticated client connection, opened only for explicit h2 exchanges.
// net/http owns HPACK, flow control, and stream allocation. We never replay a
// POST after failure, even if the peer closes before its echo reaches us.
type h2Client struct {
	mu   sync.Mutex
	conn *http.ClientConn
	wire *h2Wire
	port int
	pin  string
	last uint32
}

var errH2Pin = errors.New("HTTP/2 loopback certificate mismatch")

func (c *h2Client) connect(ctx context.Context, addr, pin string) error {
	expected, err := hex.DecodeString(pin)
	if err != nil || len(expected) != sha256.Size {
		return errH2Pin
	}
	cfg := &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, NextProtos: []string{"h2"},
		// The local leaf is ephemeral and self-signed. Trust only its exact
		// DER digest from the private fixture pipe, before any HTTP/2 writes.
		InsecureSkipVerify: true,
		VerifyConnection: func(state tls.ConnectionState) error {
			if state.NegotiatedProtocol != "h2" || len(state.PeerCertificates) != 1 {
				return errors.New("expected pinned HTTP/2 loopback TLS peer")
			}
			leaf := state.PeerCertificates[0]
			digest := sha256.Sum256(leaf.Raw)
			if subtle.ConstantTimeCompare(digest[:], expected) != 1 || leaf.VerifyHostname("127.0.0.1") != nil {
				return errH2Pin
			}
			return nil
		},
	}
	var wire *h2Wire
	var protocols http.Protocols
	protocols.SetHTTP2(true)
	tr := http.Transport{
		Protocols: &protocols, DisableCompression: true, MaxResponseHeaderBytes: maxHTTPHeader,
		HTTP2: &http.HTTP2Config{MaxReadFrameSize: h2FrameLimit, WriteByteTimeout: 3 * time.Second},
		DialTLSContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			d := tls.Dialer{Config: cfg}
			raw, err := d.DialContext(ctx, "tcp4", addr)
			if err != nil {
				return nil, err
			}
			wire = &h2Wire{Conn: raw.(*tls.Conn), sent: h2Direction{preface: h2Preface}}
			return wire, nil
		},
	}
	cc, err := tr.NewClientConn(ctx, "https", addr)
	if err != nil {
		if wire != nil {
			_ = wire.Close()
		}
		return err
	}
	c.conn, c.wire = cc, wire
	return nil
}

func (c *h2Client) close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.release()
}

func (c *h2Client) release() error {
	cc := c.conn
	c.conn, c.wire, c.port, c.pin, c.last = nil, nil, 0, "", 0
	if cc != nil {
		return cc.Close()
	}
	return nil
}

func (c *h2Client) exchange(port int, pin, body string, rules []Rule) (result object, err error) {
	// Reject oversize replacements before reserving a stream or writing
	// anything. Let the transport encode lengths from the new JSON bytes.
	if port < 1 || port > 65535 || !validBody([]byte(body)) || !validRules(rules) {
		return nil, sdk.Invalid
	}
	out, changed, err := rewriteBody("http", []byte(body), rules)
	if err != nil {
		return nil, sdk.Invalid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://"+addr+"/echo", bytes.NewReader(out))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	if c.conn == nil {
		if err := c.connect(ctx, addr, pin); err != nil {
			return nil, err
		}
		c.port, c.pin = port, pin
	} else if port != c.port || subtle.ConstantTimeCompare([]byte(pin), []byte(c.pin)) != 1 {
		return nil, errH2Pin
	}
	// A transport or observation failure invalidates this connection. Never
	// associate its partial frames with a later request.
	defer func() {
		if err != nil {
			err = errors.Join(err, c.release())
		}
	}()
	resp, err := c.conn.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	in, readErr := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody+1))
	if err := errors.Join(readErr, resp.Body.Close()); err != nil {
		return nil, err
	}
	if resp.ProtoMajor != 2 || resp.TLS == nil || resp.TLS.Version != tls.VersionTLS13 ||
		resp.TLS.NegotiatedProtocol != "h2" || resp.StatusCode != http.StatusOK ||
		resp.Header.Get("Content-Type") != "application/json" || resp.ContentLength != int64(len(out)) ||
		!bytes.Equal(in, out) {
		return nil, errors.New("invalid HTTP/2 loopback echo")
	}
	sent, received := c.wire.take()
	if !sent.end || !received.end || sent.id != received.id || sent.id <= c.last ||
		!bytes.Equal(sent.data, out) || !bytes.Equal(received.data, in) {
		return nil, errors.New("HTTP/2 stream observations disagree")
	}
	c.last = sent.id
	return object{
		"backend": "go", "protocol": "h2", "tlsVersion": "TLS1.3", "alpn": resp.TLS.NegotiatedProtocol, "thumbprint": pin,
		"original": body, "sent": string(sent.data), "received": string(received.data), "changed": changed,
		"requestBytes": sent.size, "responseBytes": received.size, "streamID": sent.id,
		"requestFrames": sent.frames, "responseFrames": received.frames,
	}, nil
}
