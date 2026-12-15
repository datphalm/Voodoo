//go:build windows && amd64

package main

import (
	"errors"
	"testing"

	"voodoo/internal/journal"
	"voodoo/internal/vdp"
)

// A receipt owns the rule table, including streams negotiated after apply.
// Rollback must change the next message without reconnecting any peer.
func testMixedRuleUndo(t *testing.T, exe string) {
	wal := journal.WALStore{Dir: t.TempDir()}
	c, err := vdp.StartOwned(t.Context(), wal, exe)
	if err != nil {
		t.Fatal(err)
	}
	s := trackNetE2E(t, exe, c)
	claims, err := wal.Pending(t.Context())
	if err != nil || len(claims) != 1 || claims[0].Kind != "driver" || claims[0].ID == "" || claims[0].PID <= 0 {
		t.Fatalf("missing owned loopback driver claim: %v, %v", claims, err)
	}
	const body = `{"message":"old","id":9007199254740993}`
	const edited = `{"message":"edited","id":9007199254740993}`
	for _, args := range []object{
		{"backend": "openssl", "protocol": "h2", "body": body},
		{"backend": "go", "protocol": "ws", "body": body},
		{"backend": "go", "protocol": "h2", "body": body, "port": 443},
		{"backend": "schannel", "protocol": "ws-binary", "body": body, "host": "127.0.0.1"},
	} {
		var rpc *vdp.RPCError
		if _, err := s.invoke("exchange", args); !errors.As(err, &rpc) || rpc.Code != -32602 {
			t.Fatalf("expected invalid arguments, got %v", err)
		}
	}
	if got := loopJSON[serverReport](t, s.read("server")); got != s.server {
		t.Fatalf("rejected endpoint changed server counters: %+v", got)
	}
	before := s.action("rule.add", Rule{Field: "message", From: "old", To: "edited", Scope: "both"})
	override := s.action("rule.remove", object{"index": 0})
	// First start h2 while a removal is outstanding. Then unwind both
	// receipts across transports with an already-established h2 session.
	var stream uint32
	for round, want := range []string{body, edited, body} {
		switch round {
		case 1:
			s.undo(override.UndoID)
		case 2:
			s.undo(before.UndoID)
		}
		for _, target := range []endpoint{{"go", "h2"}, {"openssl", "chunked"}, {"schannel", "ws-binary-fragmented"}} {
			e := s.action("exchange", object{"backend": target.backend, "protocol": target.protocol, "body": body})
			got := loopJSON[struct {
				Backend, Protocol, Original, Sent, Received, Thumbprint string
				Changed                                                 bool
				StreamID                                                uint32
			}](t, e.Value)
			if got.Backend != target.backend || got.Protocol != target.protocol || got.Original != body || got.Sent != want || got.Received != want ||
				got.Changed != (want != body) || got.Thumbprint != s.server.Thumbprint {
				t.Fatalf("round %d %s rule result or pin mismatch", round, target.protocol)
			}
			if target.protocol == "h2" {
				if got.StreamID%2 != 1 || got.StreamID <= stream {
					t.Fatalf("h2 stream did not advance: %d -> %d", stream, got.StreamID)
				}
				stream = got.StreamID
			}
		}
	}
	got := loopJSON[struct {
		PID                                                  uint32
		Active, Connections, H2, HTTP, Chunked, WS, BinaryWS int
	}](t, s.read("server"))
	if got.PID != s.server.PID || got.Active != 5 || got.Connections != 5 || got.H2 != 3 || got.HTTP != 3 || got.Chunked != 3 || got.WS != 3 || got.BinaryWS != 3 {
		t.Fatalf("unexpected echo counts after mixed undo: %+v", got)
	}
	if len(loopJSON[[]Rule](t, s.read("rules"))) != 0 || len(loopJSON[[]netTrace](t, s.read("trace"))) != 4 {
		t.Fatal("pending rule or unexpected trace length")
	}
	t.Logf("single certificate and five live transports, last h2 stream %d, server counters %+v", stream, got)
	// Rule rollback leaves the live process claim intact until driver close.
	pending, err := wal.Pending(t.Context())
	if err != nil || len(pending) != 1 || pending[0].ID != claims[0].ID || pending[0].PID != claims[0].PID {
		t.Fatalf("lost owned process during rule undo: %v, %v", pending, err)
	}
	s.close()
	if err := wal.Verify(t.Context()); err != nil {
		t.Fatal(err)
	}
	if pending, err := wal.Pending(t.Context()); err != nil || len(pending) != 0 {
		t.Fatalf("loopback WAL after close: %v, %v", pending, err)
	}
}
