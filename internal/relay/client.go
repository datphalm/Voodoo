package relay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

type Client struct {
	conn     *websocket.Conn
	id, room string
}

func (c *Client) ID() string { return c.id }
func (c *Client) Close() error {
	err := c.conn.CloseNow()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func Join(ctx context.Context, baseURL, code, token string) (*Client, error) {
	if !validCode(code) || len(token) < 32 || len(token) > 4096 {
		return nil, errors.New("expected six-character room code and relay secret or room token")
	}
	if !strings.HasPrefix(token, "v1.") {
		token = RoomToken(token, code)
	}
	c, err := dial(ctx, baseURL, "/ws/room/"+code, token, false)
	if err != nil {
		return nil, err
	}
	client := &Client{conn: c, room: code}
	hello, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	welcome, err := client.Read(hello)
	if err != nil {
		client.Close()
		return nil, errors.New("relay did not admit peer")
	}
	client.id = welcome.PeerID
	return client, nil
}

func validPeer(id string) bool {
	if len(id) < 1 || len(id) > 60 {
		return false
	}
	for _, c := range id {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func (c *Client) Send(ctx context.Context, event string, data json.RawMessage) error {
	return c.SendTo(ctx, "", event, data)
}

func (c *Client) SendTo(ctx context.Context, to, event string, data json.RawMessage) error {
	if len(event) > 64 || !utf8.ValidString(event) || to != "" && !validPeer(to) || len(data) > MaxFrameBytes || !utf8.Valid(data) || !json.Valid(data) {
		return errors.New("invalid relay message")
	}
	out, err := json.Marshal(Frame{Type: "msg", To: to, Event: event, Data: data})
	if err != nil {
		return err
	}
	// The server inserts both these fields before forwarding.
	if len(out)+len(c.id)+len(c.room)+len(`,"room":"","from":""`) > MaxFrameBytes {
		return errors.New("relay message exceeds frame limit")
	}
	return write(ctx, c.conn, out)
}

func (c *Client) Read(ctx context.Context) (Frame, error) {
	typ, b, err := c.conn.Read(ctx)
	if err != nil {
		// A remote close reason is arbitrary text and can include the bearer.
		if ctx.Err() != nil {
			return Frame{}, ctx.Err()
		}
		if code := websocket.CloseStatus(err); code != -1 {
			return Frame{}, websocket.CloseError{Code: code}
		}
		return Frame{}, errors.New("relay read failed")
	}
	if typ != websocket.MessageText {
		return Frame{}, errFrame
	}
	return decodeFrame(b, c.room, c.id)
}

var errFrame = errors.New("invalid relay frame")

// A remote server is untrusted even after a successful TLS handshake.
// Bind replies to the joined room and accept the welcome exactly once.
func decodeFrame(data []byte, room, peerID string) (Frame, error) {
	var f Frame
	if len(data) > MaxFrameBytes || !utf8.Valid(data) || json.Unmarshal(data, &f) != nil || f.Room != room {
		return Frame{}, errFrame
	}
	switch f.Type {
	case "welcome":
		if peerID != "" || !validPeer(f.PeerID) || len(f.Peers) > 255 {
			return Frame{}, errFrame
		}
		seen := map[string]bool{f.PeerID: true}
		for _, id := range f.Peers {
			if !validPeer(id) || seen[id] {
				return Frame{}, errFrame
			}
			seen[id] = true
		}
	case "join", "leave":
		if peerID == "" || !validPeer(f.PeerID) || f.PeerID == peerID {
			return Frame{}, errFrame
		}
	case "msg":
		if peerID == "" || !validPeer(f.From) || f.From == peerID || f.To != "" && f.To != peerID || len(f.Event) > 64 || len(f.Data) == 0 {
			return Frame{}, errFrame
		}
	default:
		return Frame{}, errFrame
	}
	return f, nil
}

// Only an explicit, bare server address is accepted. Never follow redirects
// with a bearer or resolve a DNS name twice between validation and dialing.
func dial(ctx context.Context, base, path, token string, local bool) (*websocket.Conn, error) {
	u, err := url.Parse(base)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.RawPath != "" || u.Path != "" && u.Path != "/" || strings.ContainsAny(base, "#%\\") || strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("invalid relay address")
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return nil, errors.New("invalid relay port")
		}
	}
	literal, parseErr := netip.ParseAddr(u.Hostname())
	loop := parseErr == nil && literal.IsLoopback()
	if u.Scheme != "wss" && !(u.Scheme == "ws" && loop) || local && (u.Scheme != "ws" || u.Hostname() != "127.0.0.1" || u.Port() == "") {
		return nil, errors.New("relay requires wss off loopback and Sidecar requires numeric loopback")
	}
	if !loop && parseErr == nil && !public(literal) {
		return nil, errors.New("relay requires a public destination")
	}
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("relay resolution failed")
			}
			for _, ip := range ips {
				if loop && ip.Unmap() != literal.Unmap() || !loop && !public(ip) {
					return nil, errors.New("relay destination blocked")
				}
			}
			d := net.Dialer{Timeout: 5 * time.Second}
			for _, ip := range ips {
				if c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port)); err == nil {
					return c, nil
				}
			}
			return nil, errors.New("relay connection failed")
		},
	}
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	headers := make(http.Header)
	headers.Set("Authorization", "Bearer "+token)
	u.Path = ""
	c, resp, err := websocket.Dial(ctx, u.String()+path, &websocket.DialOptions{HTTPClient: client, HTTPHeader: headers})
	if err != nil {
		if resp != nil {
			return nil, fmt.Errorf("relay handshake HTTP %d", resp.StatusCode)
		}
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Transport errors can include the full request path or response headers.
		return nil, errors.New("relay handshake failed, check address and TLS certificate")
	}
	c.SetReadLimit(MaxFrameBytes)
	return c, nil
}

var reserved = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/96"),
	netip.MustParsePrefix("64:ff9b::/96"),
	netip.MustParsePrefix("64:ff9b:1::/48"),
	netip.MustParsePrefix("2001::/32"),
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"),
}

func public(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" {
		return false
	}
	for _, p := range reserved {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// Bridge synchronizes room broadcasts. Messages from other local bridges are
// excluded to prevent echo loops even when multiple relay links share a Sidecar.
func Bridge(ctx context.Context, c *Client, sidecarWSURL, sidecarToken, localRoom string) error {
	if localRoom == "" || localRoom == "." || localRoom == ".." || len(localRoom) > 64 || sidecarToken == "" || strings.ContainsFunc(localRoom, func(r rune) bool {
		return !(r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || strings.ContainsRune(".@_-", r))
	}) {
		return errors.New("invalid Sidecar room or missing token")
	}
	id := "vr_" + c.ID()
	side, err := dial(ctx, sidecarWSURL, "/ws/room/"+localRoom+"?peer="+url.QueryEscape(id), sidecarToken, true)
	if err != nil {
		return err
	}
	defer side.CloseNow()
	hello, stop := context.WithTimeout(ctx, 5*time.Second)
	_, raw, err := side.Read(hello)
	stop()
	var welcome struct {
		Type string
		Self struct{ ID string }
	}
	if err != nil || json.Unmarshal(raw, &welcome) != nil || welcome.Type != "welcome" || welcome.Self.ID != id {
		return errors.New("Sidecar bridge admission failed")
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 2)
	go func() {
		for {
			_, b, err := side.Read(work)
			if err != nil {
				done <- err
				return
			}
			var f Frame
			if json.Unmarshal(b, &f) != nil || f.Type != "msg" || f.To != "" || strings.HasPrefix(f.From, "vr_") {
				continue
			}
			if err := c.Send(work, f.Event, f.Data); err != nil {
				done <- err
				return
			}
		}
	}()
	go func() {
		for {
			f, err := c.Read(work)
			if err != nil {
				done <- err
				return
			}
			if f.Type != "msg" || f.To != "" {
				continue
			}
			b, err := json.Marshal(Frame{Type: "msg", Event: f.Event, Data: f.Data})
			if err == nil {
				err = write(work, side, b)
			}
			if err != nil {
				done <- err
				return
			}
		}
	}()
	err = <-done
	cancel()
	<-done
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return err
}
