package main

import (
	"bytes"
	"encoding/json"
	"encoding/json/jsontext"
	"reflect"
	"slices"
	"testing"
)

func FuzzHTTP(f *testing.F) {
	for _, p := range []string{"http", "chunked"} {
		wire, err := makeRequest(p, 8080, []byte(`{"x":"old","n":9007199254740993}`))
		if err != nil {
			f.Fatal(err)
		}
		f.Add(wire)
		f.Add(wire[:len(wire)-1])
	}
	f.Add([]byte("HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\n{}"))
	f.Add([]byte("HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n2\r\n{}\r\n0\r\n\r\n"))
	f.Fuzz(func(t *testing.T, wire []byte) {
		checkMessage(t, "http", wire)
		checkMessage(t, "chunked", wire)
	})
}

func FuzzWebSocket(f *testing.F) {
	// Use fixed masks so the seed corpus is reproducible.
	masks := [][4]byte{{1, 2, 3, 4}, {8, 7, 6, 5}, {}}
	for _, opcode := range []byte{1, 2} {
		f.Add(clientFrames([]byte(`{"x":"old"}`), opcode, masks[:1]))
		f.Add(clientFrames([]byte(`{"x":"old","inner":{"x":"old"}}`), opcode, masks))
		f.Add(clientFrames(sizedJSON(126), opcode, masks[:1]))
		f.Add([]byte{opcode, 1, '{', 0x80, 1, '}'})
		f.Add([]byte{0x80 | opcode, 126, 0, 2, '{', '}'})
	}
	f.Fuzz(func(t *testing.T, wire []byte) {
		for _, p := range []string{"ws", "ws-fragmented", "ws-binary", "ws-binary-fragmented"} {
			checkMessage(t, p, wire)
		}
	})
}

// Accept exactly one message. A same-length replacement can only shrink
// an escaped literal, so even a full-size valid request must be rewritable.
func checkMessage(t *testing.T, p string, wire []byte) {
	t.Helper()
	if len(wire) > 16<<10 {
		return
	}
	for _, response := range []bool{true, false} {
		m, err := parseMessage(p, wire, response)
		if err != nil {
			continue
		}
		var want map[string]json.RawMessage
		if len(m.body) > maxJSONBody || !jsontext.Value(m.body).IsValid() || json.Unmarshal(m.body, &want) != nil || want == nil {
			t.Fatalf("%s accepted a malformed or oversized JSON object", p)
		}
		if _, err := parseMessage(p, append(bytes.Clone(wire), 0), response); err == nil {
			t.Fatalf("%s accepted trailing bytes", p)
		}
		if response {
			if len(m.masks) != 0 {
				t.Fatalf("%s retained client masks on a response", p)
			}
			continue
		}
		var value string
		change := json.Unmarshal(want["x"], &value) == nil && value == "old"
		if change {
			want["x"] = json.RawMessage(`"new"`)
		}
		saved := bytes.Clone(wire)
		out, changed, err := transformRequest(p, wire, []Rule{{"x", "old", "new", "both"}})
		if err != nil || changed != change || !bytes.Equal(wire, saved) || !change && !bytes.Equal(out, saved) {
			t.Fatalf("%s changed=%v, want %v or mutated input: %v", p, changed, change, err)
		}
		edited, err := parseMessage(p, out, false)
		var got map[string]json.RawMessage
		if err != nil || json.Unmarshal(edited.body, &got) != nil || !reflect.DeepEqual(got, want) ||
			edited.opcode != m.opcode || !slices.Equal(edited.masks, m.masks) {
			t.Fatalf("%s lost fields or framing on rewrite: %v", p, err)
		}
	}
}

func FuzzH2Frames(f *testing.F) {
	// Split a header block, then finish a two-byte body in two DATA frames.
	seed := []byte{
		0, 0, 1, 1, 0, 0, 0, 0, 1, 0x83,
		0, 0, 1, 9, 4, 0, 0, 0, 1, 0x84,
		0, 0, 1, 0, 0, 0, 0, 0, 1, '{',
		0, 0, 1, 0, 1, 0, 0, 0, 1, '}',
	}
	f.Add(seed, byte(0), false)
	f.Add(append([]byte(h2Preface), seed...), byte(7), true)
	f.Add(seed[:len(seed)-1], byte(8), false)
	f.Add([]byte{0, 64, 1, 4, 0, 0, 0, 0, 0}, byte(3), false)
	f.Fuzz(func(t *testing.T, wire []byte, stride byte, client bool) {
		if len(wire) > 32<<10 {
			return
		}
		var whole, split h2Direction
		if client {
			whole.preface, split.preface = h2Preface, h2Preface
		}
		err := whole.feed(wire)
		var splitErr error
		for rest := wire; len(rest) > 0 && splitErr == nil; {
			n := min(len(rest), int(stride)+1)
			splitErr = split.feed(rest[:n])
			rest = rest[n:]
		}
		// A rejected preface can have consumed earlier valid fragments.
		// The error, pending frames and observations must still agree.
		if err != splitErr || err == nil && whole.preface != split.preface ||
			!bytes.Equal(whole.pending, split.pending) || !reflect.DeepEqual(whole.msg, split.msg) {
			t.Fatalf("HTTP/2 observations depend on read boundaries: whole=%v split=%v", err, splitErr)
		}
		if err != nil {
			return
		}
		m := whole.msg
		if len(whole.pending) >= 9+h2FrameLimit || m.headerBytes > maxHTTPHeader || len(m.data) > maxJSONBody ||
			len(m.frames) > 64 || m.size != m.headerBytes+len(m.data)+9*len(m.frames) {
			t.Fatal("inconsistent or unbounded HTTP/2 frame accounting")
		}
		for i, frame := range m.frames {
			if frame.StreamID != m.id || m.id&1 == 0 || m.id > 0x7fffffff ||
				(frame.Type == "HEADERS") != (i == 0) || (frame.Flags&1 != 0) != (m.end && i == len(m.frames)-1) {
				t.Fatalf("invalid stream or frame order at frame %d", i)
			}
		}
	})
}
