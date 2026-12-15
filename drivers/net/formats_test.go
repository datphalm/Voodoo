package main

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

func TestLoopbackFraming(t *testing.T) {
	for _, protocol := range []string{"chunked", "ws-fragmented", "ws-binary", "ws-binary-fragmented"} {
		t.Run(protocol, func(t *testing.T) {
			for _, pair := range [][2]int{{8, 125}, {125, 126}, {126, 125}, {375, 378}, {378, 375}, {8, maxJSONBody}, {maxJSONBody, 8}} {
				from, to := pair[0], pair[1]
				wire, err := makeRequest(protocol, 61111, sizedJSON(from))
				if err != nil {
					t.Fatal(err)
				}
				old := bytes.Clone(wire)
				rule := Rule{"x", strings.Repeat("r", from-8), strings.Repeat("r", to-8), "both"}
				noop := rule
				noop.Scope = "http"
				if protocol == "chunked" {
					noop.Scope = "ws"
				}
				if unchanged, changed, err := transformRequest(protocol, wire, []Rule{noop}); err != nil || changed || !bytes.Equal(unchanged, old) {
					t.Fatalf("wrong protocol scope: %v", err)
				}
				result, changed, err := transformRequest(protocol, wire, []Rule{rule})
				if err != nil || !changed || !bytes.Equal(wire, old) {
					t.Fatalf("transform %d to %d: %v", from, to, err)
				}
				want := sizedJSON(to)
				if protocol == "chunked" {
					// Let the net/http reader independently enforce the chunk
					// sizes, terminator, trailer block and keep-alive boundary.
					r := bufio.NewReader(bytes.NewReader(append(bytes.Clone(result), "NEXT"...)))
					req, err := http.ReadRequest(r)
					if err != nil {
						t.Fatal(err)
					}
					body, err := io.ReadAll(req.Body)
					req.Body.Close()
					if err != nil || req.ContentLength != -1 || !slices.Equal(req.TransferEncoding, []string{"chunked"}) || len(req.Trailer) != 0 ||
						req.Host != "127.0.0.1:61111" || req.RequestURI != "/echo" || !bytes.Equal(body, want) {
						t.Fatalf("failed HTTP rewrite %v", err)
					}
					rest, err := io.ReadAll(r)
					if err != nil || string(rest) != "NEXT" {
						t.Fatal("next HTTP message damaged", err)
					}
					continue
				}
				before, err := parseMessage(protocol, wire, false)
				if err != nil {
					t.Fatal(err)
				}
				edited, err := parseMessage(protocol, result, false)
				if err != nil || !bytes.Equal(edited.body, want) || !slices.Equal(edited.masks, before.masks) {
					t.Fatalf("lost masked payload or keys: %v", err)
				}
				// Check each client frame without the fixture decoder.
				for i, key := range before.masks {
					header := byte(0)
					if i == 0 {
						header = 1
						if strings.Contains(protocol, "binary") {
							header = 2
						}
					}
					if i == len(before.masks)-1 {
						header |= 128
					}
					if len(result) < 2 || result[0] != header || result[1]&128 == 0 {
						t.Fatal("bad FIN, opcode or mask bit")
					}
					n := int(result[1] & 127)
					result = result[2:]
					if n == 126 {
						if len(result) < 2 || binary.BigEndian.Uint16(result) < 126 {
							t.Fatal("bad extended length")
						}
						n = int(binary.BigEndian.Uint16(result))
						result = result[2:]
					} else if n == 127 {
						t.Fatal("noncanonical WS size")
					}
					if n > len(want) || len(result) < 4+n || !bytes.Equal(result[:4], key[:]) {
						t.Fatal("bad WS length or key")
					}
					for j, v := range want[:n] {
						if result[4+j]^key[j%4] != v {
							t.Fatalf("bad payload in fragment %d", i)
						}
					}
					result = result[4+n:]
					want = want[n:]
				}
				if len(want) != 0 || len(result) != 0 {
					t.Fatal("unexpected WebSocket suffix")
				}
			}
		})
	}
	// Two fragments split the UTF-8 encoding of U+00E9.
	response := []byte{0x01, 7, '{', '"', 'x', '"', ':', '"', 0xc3, 0x80, 3, 0xa9, '"', '}'}
	if got, err := payload("ws-fragmented", response, true); err != nil || string(got) != `{"x":"é"}` {
		t.Fatal("valid fragmented UTF-8 lost", err)
	}
}

func TestRejectMalformedFormats(t *testing.T) {
	for _, protocol := range []string{"chunked", "ws-fragmented", "ws-binary", "ws-binary-fragmented"} {
		wire, err := makeRequest(protocol, 1234, []byte(`{"x":"ok"}`))
		if err != nil {
			t.Fatal(err)
		}
		for i := range wire {
			if _, _, err := transformRequest(protocol, wire[:i], nil); err == nil {
				t.Fatalf("accepted %s truncated at %d", protocol, i)
			}
		}
		if _, _, err := transformRequest(protocol, append(bytes.Clone(wire), wire...), nil); err == nil {
			t.Fatalf("accepted concatenated %s messages", protocol)
		}
	}
	head := "POST /echo HTTP/1.1\r\nHost: 127.0.0.1:1234\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n"
	for _, suffix := range []string{
		"Content-Length: 12\r\n\r\n2\r\n{}\r\n0\r\n\r\n", "transfer-encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n",
		"\r\n2;ext=yes\r\n{}\r\n0\r\n\r\n", "\r\n2\r\n{}\r\n0\r\nTrailer: yes\r\n\r\n",
		"\r\n+2\r\n{}\r\n0\r\n\r\n", "\r\nFFFF\r\n{}\r\n0\r\n\r\n", "\r\n00002\r\n{}\r\n0\r\n\r\n",
		"\r\n2\r\n{}--0\r\n\r\n", "\r\n1\r\n{\r\n0\r\n\r\n", "\r\n1\r\n{\r\n" + strings.Repeat("1\r\n \r\n", 63) + "1\r\n}\r\n0\r\n\r\n",
	} {
		if _, _, err := transformRequest("chunked", []byte(head+suffix), nil); err == nil {
			t.Fatalf("accepted malformed chunks %.48q", suffix)
		}
	}
	ws := []byte{0x02, 1, '{', 0x80, 1, '}'}
	if got, err := payload("ws-binary-fragmented", ws, true); err != nil || string(got) != "{}" {
		t.Fatal("valid binary fragments rejected")
	}
	for _, bad := range [][]byte{
		{0x00, 1, '{', 0x80, 1, '}'}, {0x01, 1, '{', 0x80, 1, '}'}, {0x02, 1, '{', 0x82, 1, '}'}, {0x02, 1, '{', 0x00, 1, '}'},
		{0x02, 1, '{', 0x80, 0x81, 0, 0, 0, 0, '}'}, {0x02, 1, '{', 0xc0, 1, '}'}, {0x02, 1, '{', 0x80, 126, 0, 1, '}'},
		append(append([]byte{0x02, 1, '{'}, make([]byte, 126)...), 0x80, 1, '}'),
	} {
		if _, err := payload("ws-binary-fragmented", bad, true); err == nil {
			t.Fatalf("accepted malformed WS %.16x", bad)
		}
	}
}
