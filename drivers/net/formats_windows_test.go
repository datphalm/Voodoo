//go:build windows && amd64

package main

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"voodoo/internal/vdp"
)

type formatTrace struct {
	netTrace
	TLSVersion                                 string
	Opcode                                     int
	ChunkBytes, FrameBytes, ResponseFrameBytes []int
}

func (s *netE2E) checkFormat(backend, protocol, body, want string) {
	t := s.t
	t.Helper()
	peer := s.peers[backend+"/"+streamProtocol(protocol)]
	got := loopJSON[formatTrace](t, s.action("exchange", object{"backend": backend, "protocol": protocol, "body": body}).Value)
	expectedTLS := "TLS1.2"
	if backend == "openssl" {
		expectedTLS = "TLS1.3"
	}
	if got.PID != peer.PID || got.TLSVersion != expectedTLS || got.Thumbprint != s.server.Thumbprint ||
		got.Backend != backend || got.Protocol != protocol || got.Original != body || got.Sent != want || got.Received != want ||
		got.Changed != (body != want) || got.Reads <= peer.Reads || got.Writes <= peer.Writes {
		t.Fatalf("unexpected %s/%s pin, version, identity or payload", backend, protocol)
	}
	lengths := func(parts []int) int {
		sum := 0
		for _, n := range parts {
			if n <= 0 {
				t.Fatal("empty fixture fragment")
			}
			sum += n
		}
		return sum
	}
	if protocol == "chunked" {
		if len(got.ChunkBytes) < 2 || lengths(got.ChunkBytes) != len(want) || got.RequestBytes <= len(want) || got.ResponseBytes <= len(want) {
			t.Fatalf("unexpected chunk sizes %v", got.ChunkBytes)
		}
		t.Logf("%s PID %d, changed=%t, chunks %v, request %d bytes", got.TLSVersion, got.PID, got.Changed, got.ChunkBytes, got.RequestBytes)
		return
	}
	opcode := 1
	if strings.Contains(protocol, "binary") {
		opcode = 2
	}
	if got.Opcode != opcode || (len(got.FrameBytes) > 1) != strings.HasSuffix(protocol, "-fragmented") ||
		lengths(got.FrameBytes) != len(want) || lengths(got.ResponseFrameBytes) != len(want) {
		t.Fatalf("unexpected WS opcode %d, frame sizes %v -> %v", got.Opcode, got.FrameBytes, got.ResponseFrameBytes)
	}
	wireSize := func(parts []int, mask int) int {
		sum := 0
		for _, n := range parts {
			sum += 2 + mask + n
			if n >= 126 {
				sum += 2
			}
		}
		return sum
	}
	if got.RequestBytes != wireSize(got.FrameBytes, 4) || got.ResponseBytes != wireSize(got.ResponseFrameBytes, 0) {
		t.Fatal("WS frame headers disagree with observed wire sizes")
	}
	t.Logf("%s PID %d, changed=%t, opcode %d, frames %v -> %v", got.TLSVersion, got.PID, got.Changed, got.Opcode, got.FrameBytes, got.ResponseFrameBytes)
}

func TestLoopbackFormats(t *testing.T) {
	original := startNetE2E(t, buildNetE2E(t))
	original.checkPins()
	const body = `{"x":"old","i":9007199254740993}`
	replacement := strings.Repeat("Đèn", 120)
	want := strings.Replace(body, "old", replacement, 1)
	for _, backend := range []string{"openssl", "schannel"} {
		t.Run(backend, func(t *testing.T) {
			for _, protocol := range []string{"chunked", "ws-fragmented", "ws-binary", "ws-binary-fragmented"} {
				t.Run(protocol, func(t *testing.T) {
					s := *original
					s.t = t
					scope := streamProtocol(protocol)
					rule := Rule{Field: "x", From: "old", To: replacement, Scope: scope}
					s.checkFormat(backend, protocol, body, body)
					edit := s.action("rule.add", rule)
					s.checkFormat(backend, protocol, body, want)
					s.undo(edit.UndoID)
					s.checkFormat(backend, protocol, body, body)
					// Oversize escaped JSON must cancel the pending message
					// before TLS writes. The same connection must stay usable.
					rule.To = strings.Repeat("\n", 4096)
					oversized := s.action("rule.add", rule)
					before := loopJSON[[]netPeer](t, s.read("clients"))
					var rpc *vdp.RPCError
					if _, err := s.invoke("exchange", object{"backend": backend, "protocol": protocol, "body": body}); !errors.As(err, &rpc) || rpc.Code != -32602 {
						t.Fatalf("oversize transform: %v", err)
					}
					after := loopJSON[[]netPeer](t, s.read("clients"))
					if len(before) != 4 || len(after) != len(before) {
						t.Fatal("unexpected peer count")
					}
					for i, c := range after {
						if c.PID != before[i].PID || c.Writes != before[i].Writes {
							t.Fatal("invalid transform wrote TLS or replaced client")
						}
					}
					s.undo(oversized.UndoID)
					s.checkFormat(backend, protocol, string(sizedJSON(maxJSONBody)), string(sizedJSON(maxJSONBody)))
					traces := loopJSON[[]formatTrace](t, s.read("trace"))
					if len(traces) != 4 || traces[0].Changed || !traces[1].Changed || traces[2].Changed || traces[3].Changed ||
						traces[0].Protocol != protocol || traces[0].Backend != backend || !slices.Equal(traces[0].FrameBytes, traces[2].FrameBytes) ||
						!slices.Equal(traces[0].ChunkBytes, traces[2].ChunkBytes) {
						t.Fatal("trace omitted format data or included rejected write")
					}
				})
			}
		})
	}
	end := loopJSON[struct{ Active, Connections, HTTP, Chunked, WS, BinaryWS int }](t, original.read("server"))
	if end.Active != 4 || end.Connections != 6 || end.HTTP != 8 || end.Chunked != 8 || end.WS != 24 || end.BinaryWS != 16 {
		t.Fatalf("unexpected protocol totals %+v", end)
	}
	t.Logf("server verified %+v", end)
	original.close()
}
