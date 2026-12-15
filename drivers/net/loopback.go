package main

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha1" // RFC 6455 section 4.2.2 mandates SHA-1 for the upgrade nonce.
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"

	kit "voodoo/drivers/internal/driverkit"
	sdk "voodoo/sdk/vdp/go"
)

type object = kit.Object

type endpoint struct{ backend, protocol string }
type stream struct {
	endpoint
	child *kit.Child
}

func (c *stream) verified(status object, pin string) bool {
	expected := "TLS1.2"
	if c.backend == "openssl" {
		expected = "TLS1.3"
	}
	return status["pid"] == float64(c.child.PID()) && status["thumbprint"] == pin && status["tlsVersion"] == expected
}

type loopback struct {
	host      *kit.LaunchOptions
	startHost func() (*kit.Child, error)
	dir       string
	port      int
	pin       string
	server    *kit.Child
	clients   []stream
}

func (l *loopback) launch(name string) (*kit.Child, error) {
	if name == "schannel" && l.startHost != nil {
		return l.startHost()
	}
	cmd := exec.Command(filepath.Join(l.dir, name+"-fixture.exe"))
	cmd.Dir = l.dir
	if name == "openssl" {
		// Only this executable needs the two MSYS2 OpenSSL libraries.
		cmd.Env = append(cmd.Environ(), "PATH=C:\\msys64\\ucrt64\\bin;"+os.Getenv("PATH"))
	}
	return kit.Launch(cmd)
}

func (l *loopback) start() (err error) {
	if l.server != nil {
		return nil
	}
	l.dir, err = kit.FixtureDir()
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, l.close())
		}
	}()
	if l.host.Enabled() {
		// Verify and pin before creating the server or starting any
		// concurrent clients. Each Schannel stream gets its own host.
		l.startHost, err = l.host.Plugin(l.dir, "voodoo-net-rt.dll")
		if err != nil {
			return err
		}
	}
	l.server, err = l.launch("server")
	if err != nil {
		return err
	}
	status, err := l.server.Call("status")
	if err != nil {
		return err
	}
	port, _ := status["port"].(float64)
	l.port = int(port)
	l.pin, _ = status["thumbprint"].(string)
	_, err = hex.DecodeString(l.pin)
	if err != nil || len(l.pin) != 64 || port < 1 || port > 65535 || float64(l.port) != port || status["pid"] != float64(l.server.PID()) {
		return errors.New("invalid loopback server identity")
	}
	l.clients = []stream{
		{endpoint: endpoint{"schannel", "http"}}, {endpoint: endpoint{"schannel", "ws"}},
		{endpoint: endpoint{"openssl", "http"}}, {endpoint: endpoint{"openssl", "ws"}},
	}
	return l.parallel(func(c *stream) error {
		var err error
		c.child, err = l.launch(c.backend)
		if err != nil {
			return err
		}
		status, err := c.child.Call(fmt.Sprintf("open %d %s %s", l.port, l.pin, c.protocol))
		if err != nil {
			return err
		}
		if !c.verified(status, l.pin) {
			return errors.New("unverified client identity")
		}
		if c.protocol == "ws" {
			return c.upgrade()
		}
		return nil
	})
}

// Never share a pipe or TLS state between goroutines. The frozen VDP SDK
// serializes dispatch. Within a batch all four sessions run concurrently.
func (l *loopback) parallel(run func(*stream) error) error {
	var wg sync.WaitGroup
	errs := make([]error, len(l.clients))
	for i := range l.clients {
		wg.Go(func() {
			c := &l.clients[i]
			if err := run(c); err != nil {
				errs[i] = fmt.Errorf("%s/%s: %w", c.backend, c.protocol, err)
			}
		})
	}
	wg.Wait()
	return errors.Join(errs...)
}

func (l *loopback) close() error {
	err := l.parallel(func(c *stream) error { return c.child.Close() })
	l.clients = nil
	err = errors.Join(err, l.server.Close())
	l.server = nil
	l.startHost = nil
	return errors.Join(err, l.host.Close())
}

func (c *stream) upgrade() error {
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	result, err := c.child.Call("upgrade " + key)
	if err != nil {
		return err
	}
	raw, err := unhex(result, "received")
	if err != nil {
		return err
	}
	resp, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(raw)), nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	accept := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.StatusCode != 101 || !strings.EqualFold(resp.Header.Get("Connection"), "Upgrade") ||
		!strings.EqualFold(resp.Header.Get("Upgrade"), "websocket") ||
		resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(accept[:]) ||
		resp.Header.Get("Sec-WebSocket-Extensions") != "" {
		return errors.New("invalid loopback WebSocket upgrade")
	}
	return nil
}

func (l *loopback) reject(backend string) (out object, err error) {
	if backend != "schannel" && backend != "openssl" {
		return nil, sdk.Invalid
	}
	test, err := l.launch(backend)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, test.Close()) }()
	pin, _ := hex.DecodeString(l.pin)
	pin[0] ^= 1
	reply, err := test.Call(fmt.Sprintf("open %d %x http", l.port, pin))
	if err != nil {
		return nil, err
	}
	if reply["rejected"] != true || reply["reason"] != "pin mismatch" || reply["observed"] != l.pin ||
		reply["writes"] != float64(0) || reply["pid"] != float64(test.PID()) {
		return nil, errors.New("bad certificate pin was not explicitly rejected")
	}
	reply["backend"] = backend
	return kit.Value(reply), nil
}

func (l *loopback) status() (object, []object, error) {
	server, err := l.server.Call("status")
	if err != nil {
		return nil, nil, err
	}
	if server["thumbprint"] != l.pin || server["pid"] != float64(l.server.PID()) {
		return nil, nil, errors.New("loopback identity changed")
	}
	clients := make([]object, 0, len(l.clients))
	for _, c := range l.clients {
		status, err := c.child.Call("status")
		if err != nil {
			return nil, nil, err
		}
		if !c.verified(status, l.pin) {
			return nil, nil, errors.New("client identity changed")
		}
		status["backend"], status["protocol"] = c.backend, c.protocol
		clients = append(clients, status)
	}
	return server, clients, nil
}

func unhex(result object, key string) ([]byte, error) {
	encoded, ok := result[key].(string)
	if !ok || len(encoded) == 0 || len(encoded) > 2*16384 {
		return nil, errors.New("missing TLS observation")
	}
	return hex.DecodeString(encoded)
}

// Stage each message in its originating fixture. No TLS write takes place
// until the entire batch is parseable and all transformed lengths fit.
func (c *stream) prepare(port int, protocol, body string, rules []Rule) ([]byte, bool, error) {
	wire, err := makeRequest(protocol, port, []byte(body))
	if err != nil {
		return nil, false, sdk.Invalid
	}
	prepared, err := c.child.Call("prepare " + hex.EncodeToString(wire))
	if err != nil {
		return nil, false, err
	}
	original, err := unhex(prepared, "original")
	if err != nil || !bytes.Equal(original, wire) {
		return nil, false, errors.New("unexpected pending message")
	}
	transformed, changed, err := transformRequest(protocol, original, rules)
	if err != nil {
		return nil, false, sdk.Invalid
	}
	return transformed, changed, nil
}

func (c *stream) commit(wire []byte, protocol, body, pin string, changed bool) (object, error) {
	sent, err := c.child.Call("commit " + hex.EncodeToString(wire))
	if err != nil {
		return nil, err
	}
	if !c.verified(sent, pin) {
		return nil, errors.New("unverified exchange")
	}
	request, err := unhex(sent, "sent")
	if err != nil || !bytes.Equal(request, wire) {
		return nil, errors.New("pre-encrypt bytes disagree")
	}
	response, err := unhex(sent, "received")
	if err != nil {
		return nil, err
	}
	out, err := parseMessage(protocol, request, false)
	if err != nil {
		return nil, err
	}
	in, err := parseMessage(protocol, response, true)
	if err != nil {
		return nil, err
	}
	if !bytes.Equal(in.body, out.body) {
		return nil, errors.New("post-decrypt echo mismatch")
	}
	if c.protocol == "ws" {
		sent["opcode"], sent["frameBytes"], sent["responseFrameBytes"] = out.opcode, out.lengths, in.lengths
	} else if protocol == "chunked" {
		sent["chunkBytes"] = out.lengths
	}
	sent["backend"], sent["protocol"] = c.backend, protocol
	sent["original"], sent["sent"], sent["received"] = body, string(out.body), string(in.body)
	sent["requestBytes"], sent["responseBytes"], sent["changed"] = len(request), len(response), changed
	return sent, nil
}

func (l *loopback) traffic(which endpoint, body string, rules []Rule) ([]object, error) {
	if !validBody([]byte(body)) {
		return nil, sdk.Invalid
	}
	type pending struct {
		client   *stream
		protocol string
		wire     []byte
		changed  bool
	}
	var batch []pending
	for i := range l.clients {
		c := &l.clients[i]
		protocol := c.protocol
		if which != (endpoint{}) {
			if c.backend != which.backend || c.protocol != streamProtocol(which.protocol) {
				continue
			}
			protocol = which.protocol
		}
		wire, changed, err := c.prepare(l.port, protocol, body, rules)
		if err != nil {
			// Reject a whole invalid batch, preserving each open session.
			_, cancel := c.child.Call("cancel")
			for _, p := range batch {
				_, e := p.client.child.Call("cancel")
				cancel = errors.Join(cancel, e)
			}
			if cancel != nil {
				return nil, errors.Join(err, cancel)
			}
			return nil, err
		}
		batch = append(batch, pending{c, protocol, wire, changed})
	}
	if len(batch) == 0 {
		return nil, sdk.Invalid
	}
	results := make([]object, len(batch))
	errs := make([]error, len(batch))
	var wg sync.WaitGroup
	for i, p := range batch {
		wg.Go(func() { results[i], errs[i] = p.client.commit(p.wire, p.protocol, body, l.pin, p.changed) })
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	return results, nil
}
