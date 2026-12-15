//go:build windows && amd64 && voodoo_stress

package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"runtime"
	"runtime/pprof"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// The driver's normal four clients exercise OpenSSL and Schannel. Extra
// independent TLS connections put pressure on the same pinned server while
// using the driver's real encoders, transforms and HTTP/2 frame observer.
type pressurePeer struct {
	protocol string
	conn     net.Conn
	in       *bufio.Reader
	h2       h2Client
}

func (p *pressurePeer) open(ctx context.Context, server serverReport) error {
	if p.protocol == "h2" {
		_, err := p.h2.exchange(server.Port, server.Thumbprint, `{"warm":true}`, nil)
		return err
	}
	pin, err := hex.DecodeString(server.Thumbprint)
	if err != nil || len(pin) != sha256.Size {
		return errors.New("bad fixture pin")
	}
	dialer := tls.Dialer{Config: &tls.Config{
		MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, NextProtos: []string{"http/1.1"},
		// The private fixture's self-signed leaf is identified by its DER digest.
		InsecureSkipVerify: true,
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) != 1 || cs.NegotiatedProtocol != "http/1.1" {
				return errors.New("unexpected TLS peer")
			}
			leaf := cs.PeerCertificates[0]
			sum := sha256.Sum256(leaf.Raw)
			if subtle.ConstantTimeCompare(sum[:], pin) != 1 {
				return errors.New("fixture pin mismatch")
			}
			return leaf.VerifyHostname("127.0.0.1")
		},
	}}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(server.Port))
	p.conn, err = dialer.DialContext(ctx, "tcp4", addr)
	if err != nil {
		return err
	}
	p.in = bufio.NewReader(p.conn)
	if p.protocol == "chunked" {
		return nil
	}
	if err := p.conn.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return err
	}
	key := base64.StdEncoding.EncodeToString(nonce[:])
	_, err = fmt.Fprintf(p.conn, "GET /ws HTTP/1.1\r\nHost: %s\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n", addr, key)
	if err != nil {
		return err
	}
	resp, err := http.ReadResponse(p.in, nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	digest := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != base64.StdEncoding.EncodeToString(digest[:]) {
		return errors.New("upgrade failed")
	}
	return nil
}

func (p *pressurePeer) send(server serverReport, body, want string, rules []Rule, stream uint32) error {
	if p.protocol == "h2" {
		observed, err := p.h2.exchange(server.Port, server.Thumbprint, body, rules)
		if err != nil {
			return err
		}
		if observed["received"] != want || observed["sent"] != want || observed["changed"] != (body != want) || observed["streamID"] != stream || observed["alpn"] != "h2" || observed["tlsVersion"] != "TLS1.3" {
			return errors.New("unexpected HTTP/2 echo or stream")
		}
		return nil
	}
	wire, err := makeRequest(p.protocol, server.Port, []byte(body))
	if err != nil {
		return err
	}
	wire, changed, err := transformRequest(p.protocol, wire, rules)
	if err != nil {
		return err
	}
	out, err := parseMessage(p.protocol, wire, false)
	if err != nil || len(out.lengths) < 2 || string(out.body) != want || changed != (body != want) {
		return errors.New("bad fragmented or chunked request")
	}
	if err := p.conn.SetDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return err
	}
	n, err := p.conn.Write(wire)
	if err == nil && n != len(wire) {
		return io.ErrShortWrite
	}
	return err
}

func (p *pressurePeer) receive(want string) error {
	switch p.protocol {
	case "h2": // exchange has already validated both HEADERS/DATA sequences.
		return nil
	case "chunked":
		resp, err := http.ReadResponse(p.in, nil)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		data, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody+1))
		if err != nil {
			return err
		}
		if resp.StatusCode != 200 || resp.ContentLength != int64(len(want)) || string(data) != want {
			return errors.New("wrong HTTP echo")
		}
	default:
		// The fixture returns one unmasked frame for these short echoes.
		if len(want) > 125 {
			return errors.New("pressure sample too large")
		}
		wire := make([]byte, len(want)+2)
		if _, err := io.ReadFull(p.in, wire); err != nil {
			return err
		}
		m, err := readFrames(wire, true, 2)
		if err != nil || string(m.body) != want {
			return errors.New("wrong binary WebSocket echo")
		}
	}
	return nil
}

func pressurePhase(t *testing.T, peers []pressurePeer, limit int, work func(int, *pressurePeer) error) {
	t.Helper()
	start := make(chan struct{})
	slots := make(chan struct{}, limit)
	errs := make([]error, len(peers))
	var wg, ready sync.WaitGroup
	ready.Add(len(peers))
	for i := range peers {
		wg.Go(func() {
			ready.Done()
			<-start
			slots <- struct{}{}
			defer func() { <-slots }()
			errs[i] = work(i, &peers[i])
		})
	}
	ready.Wait()
	close(start)
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatalf("peer %d (%s) failed after joining all workers: %v", i, peers[i].protocol, err)
		}
	}
}

func (p *pressurePeer) close() error {
	if p.conn != nil {
		err := p.conn.Close()
		p.conn = nil
		return err
	}
	return p.h2.close()
}

func pressureResources(t *testing.T, server syscall.Handle, phase string) int {
	t.Helper()
	get := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessHandleCount")
	handles := func(h syscall.Handle) uint32 {
		var count uint32
		if ok, _, err := get.Call(uintptr(h), uintptr(unsafe.Pointer(&count))); ok == 0 {
			t.Fatal(err)
		}
		return count
	}
	self, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	// Compare live heap separately from the runtime's retained arenas and
	// race detector metadata. The quiescent samples include a full GC.
	if phase == "warm" || phase == "drained" {
		runtime.GC()
	}
	var stats runtime.MemStats
	runtime.ReadMemStats(&stats)
	g := runtime.NumGoroutine()
	t.Logf("%s: host goroutines=%d handles=%d private=%d heap=%d threadsCreated=%d, server handles=%d private=%d",
		phase, g, handles(self), privateCommit(t, self), stats.HeapAlloc, pprof.Lookup("threadcreate").Count(), handles(server), privateCommit(t, server))
	return g
}

func TestLoopbackPressure(t *testing.T) {
	s := startNetE2E(t, buildNetE2E(t))
	const width = 256
	const count = width*2 + width/2
	peers := make([]pressurePeer, count)
	closePeers := sync.OnceFunc(func() {
		for i := range peers {
			if err := peers[i].close(); err != nil {
				t.Error(err)
			}
		}
	})
	t.Cleanup(closePeers)
	server := s.handles[s.server.PID]
	warm := pressureResources(t, server, "warm")
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	// Bound handshake concurrency independently of request concurrency.
	pressurePhase(t, peers, 8, func(i int, p *pressurePeer) error {
		p.protocol = [5]string{"chunked", "ws-binary-fragmented", "h2", "chunked", "ws-binary-fragmented"}[i%5]
		return p.open(ctx, s.server)
	})
	type totals struct {
		PID                                                  uint32
		Connections, Active, HTTP, Chunked, H2, WS, BinaryWS int
	}
	check := func(round int) {
		t.Helper()
		got := loopJSON[totals](t, s.read("server"))
		want := totals{PID: s.server.PID, Connections: count + 4, Active: count + 4, HTTP: round * (width + 2), Chunked: round * width,
			H2: (round + 1) * (width / 2), WS: round * (width + 2), BinaryWS: round * width}
		if got != want {
			t.Fatalf("round %d: server counters %+v, want %+v", round, got, want)
		}
		t.Logf("round %d, real pinned TLS connections and completed echoes %+v", round, got)
	}
	check(0)
	pressureResources(t, server, "connected")
	edit := s.action("rule.add", Rule{"message", "old", "green Ω", "both"})
	for round := 1; round <= 2; round++ {
		if round == 2 {
			s.undo(edit.UndoID)
		}
		rules := loopJSON[[]Rule](t, s.read("rules"))
		if len(rules) != 2-round {
			t.Fatal("unexpected live rule count")
		}
		body := func(i int) string {
			return fmt.Sprintf(`{"message":"old","round":%d,"peer":%d,"n":9007199254740993}`, round, i)
		}
		want := func(i int) string {
			if round == 1 {
				return strings.Replace(body(i), "old", "green Ω", 1)
			}
			return body(i)
		}
		s.batch(body(count), want(count))
		pressurePhase(t, peers, count, func(i int, p *pressurePeer) error {
			return p.send(s.server, body(i), want(i), rules, uint32(round*2+1))
		})
		// All 512 HTTP/1 and WS requests are outstanding at the client
		// before any of those responses can be consumed.
		pressurePhase(t, peers, count, func(i int, p *pressurePeer) error { return p.receive(want(i)) })
		check(round)
	}
	pressureResources(t, server, "traffic complete")
	closePeers()
	// All extra transports must drain before the fixture's own shutdown
	// path closes its sockets. Observe completion from both endpoints.
	deadline, stop := context.WithTimeout(t.Context(), 15*time.Second)
	defer stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
	for {
		got := loopJSON[totals](t, s.read("server"))
		g := runtime.NumGoroutine()
		if got.Active == 4 && g <= warm {
			break
		}
		select {
		case <-deadline.Done():
			t.Fatalf("pressure connections not drained: active=%d, host goroutines %d -> %d", got.Active, warm, g)
		case <-poll.C:
		}
	}
	pressureResources(t, server, "drained")
	s.batch(`{"message":"old"}`, `{"message":"old"}`)
	s.close()
}
