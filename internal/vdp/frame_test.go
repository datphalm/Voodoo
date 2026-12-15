package vdp

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func TestFrames(t *testing.T) {
	frames := []Frame{
		{JSONRPC: "2.0", ID: json.RawMessage("\"" + strings.Repeat("&<>\u2028\u2029", 14) + "\""), Result: json.RawMessage("true")},
		{JSONRPC: "2.0", ID: json.RawMessage(`"reply"`), Method: MethodQuery, Params: json.RawMessage(`{"css":"button"}`)},
		{JSONRPC: "2.0", ID: json.RawMessage("1"), Result: json.RawMessage("null")},
		{JSONRPC: "2.0", Method: MethodEvent, Params: json.RawMessage(`{"topic":"save"}`)},
		{JSONRPC: "2.0", ID: json.RawMessage("23"), Error: &RPCError{Code: -32601, Message: "unsupported"}},
	}
	var buf bytes.Buffer
	for _, f := range frames {
		if err := WriteFrame(&buf, f); err != nil {
			t.Fatal(err)
		}
	}
	original := bytes.Clone(buf.Bytes())
	rd := iotest.OneByteReader(&buf)
	for _, expected := range frames {
		got, err := ReadFrame(rd)
		if err != nil || got.Method != expected.Method || !bytes.Equal(got.ID, expected.ID) {
			t.Fatal(got, err)
		}
	}
	if _, err := ReadFrame(rd); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	n := int(binary.LittleEndian.Uint32(original)) + 4
	for i := 0; i < n; i++ {
		if _, err := ReadFrame(bytes.NewReader(original[:i])); err == nil {
			t.Fatalf("accepted truncated frame of %d bytes", i)
		}
	}
	for _, bad := range []string{
		`{"jsonrpc":"1.0","id":1,"method":"ping"}`, `{"id":1,"result":true}`,
		"", "{}", "[]", `{"jsonrpc":"2.0","id":1}`,
		`{"jsonrpc":"2.0","method":""}`,
		`{"jsonrpc":"2.0","id":1,"error":null}`,
		`{"jsonrpc":"2.0","id":1,"result":null,"error":null}`,
		`{"jsonrpc":"2.0","id":1,"result":{},"method":"x"}`,
		`{"jsonrpc":"2.0","id":1,"result":{},"result":{}}`,
		`{"jsonrpc":"2.0","id":1,"ID":2,"result":{}}`,
		`{"jsonrpc":"2.0","id":false,"result":{}}`,
		`{"jsonrpc":"2.0","id":{},"result":{}}`,
		`{"jsonrpc":"2.0","id":1.2,"result":{}}`,
		`{"jsonrpc":"2.0","method":"x","params":"no"}`,
		`{"jsonrpc":"2.0","method":"x","other":3}`,
		`{"jsonrpc":"2.0","method":"x"} []`,
		`{"jsonrpc":"2.0","id":null,"method":"x"}`,
		`{"jsonrpc":"2.0","method":"` + string([]byte{255}) + `"}`,
	} {
		if _, err := DecodeFrame([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, n := range []uint32{0, MaxFrameBytes + 1, ^uint32(0)} {
		if _, err := ReadFrame(bytes.NewReader(binary.LittleEndian.AppendUint32(nil, n))); !errors.Is(err, errFrame) {
			t.Fatal(err)
		}
	}
	huge := Frame{JSONRPC: "2.0", Method: MethodEvent, Params: json.RawMessage("[" + strings.Repeat("1,", MaxFrameBytes/2) + "1]")}
	if err := WriteFrame(io.Discard, huge); !errors.Is(err, errFrame) {
		t.Fatal(err)
	}
}

func BenchmarkFrame(b *testing.B) {
	var buf bytes.Buffer
	f := Frame{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: MethodQuery, Params: json.RawMessage(`{"css":"button"}`)}
	if err := WriteFrame(&buf, f); err != nil {
		b.Fatal(err)
	}
	data := buf.Bytes()
	b.ReportAllocs()
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		if _, err := ReadFrame(bytes.NewReader(data)); err != nil {
			b.Fatal(err)
		}
	}
}

func TestWireMethodPresenceAndOwnership(t *testing.T) {
	data := []byte(`{"method":"graph.\u0071uery","jsonrpc":"2.0","id":42,"params":{"role":"input"}}`)
	f, err := DecodeFrame(data)
	clear(data)
	if err != nil || f.Method != MethodQuery || string(f.ID) != "42" || string(f.Params) != `{"role":"input"}` {
		t.Fatalf("decoded frame changed: %+v, %v", f, err)
	}
	for _, invalid := range []string{`null`, `""`, `{}`, `[]`, `42`, `false`} {
		wire := []byte(`{"jsonrpc":"2.0","id":1,"result":true,"method":` + invalid + `}`)
		if _, err := DecodeFrame(wire); !errors.Is(err, errFrame) {
			t.Fatalf("accepted method %s in a reply: %v", invalid, err)
		}
	}
}

func BenchmarkWriteFrame(b *testing.B) {
	f := Frame{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: MethodQuery, Params: json.RawMessage(`{"css":"button"}`)}
	b.ReportAllocs()
	for b.Loop() {
		if err := WriteFrame(io.Discard, f); err != nil {
			b.Fatal(err)
		}
	}
}

type shortWriter struct{}

func (shortWriter) Write(b []byte) (int, error) { return len(b) - 1, nil }

func TestOutboundFrameBounds(t *testing.T) {
	f := Frame{JSONRPC: "2.0", ID: json.RawMessage("1"), Method: MethodQuery}
	if err := WriteFrame(shortWriter{}, f); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
	if err := WriteFrame(io.Discard, Frame{}); !errors.Is(err, errFrame) {
		t.Fatal(err)
	}
	f.Params = json.RawMessage("{")
	if err := WriteFrame(io.Discard, f); err == nil {
		t.Fatal("malformed payload")
	}
	f.Params = json.RawMessage(`["` + strings.Repeat("x", MaxFrameBytes-6) + `"]`)
	if err := WriteFrame(io.Discard, f); !errors.Is(err, errFrame) {
		t.Fatal("envelope exceeded frame limit", err)
	}
	if _, err := DecodeFrame([]byte(`{"jsonrpc":"2.0",?`)); !errors.Is(err, errFrame) {
		t.Fatal(err)
	}
}

func TestStrictWireObjects(t *testing.T) {
	for _, f := range []Frame{
		{JSONRPC: "2.0", ID: json.RawMessage("1"), Result: json.RawMessage{}},
		{JSONRPC: "2.0", Method: "query", Params: json.RawMessage(`{"x":1,"x":2}`)},
		{JSONRPC: "2.0", Method: "query", Params: json.RawMessage(`[]`)},
		{JSONRPC: "2.0", ID: json.RawMessage("1"), Error: &RPCError{Code: -32000, Message: strings.Repeat("m", MaxFrameBytes+1)}},
	} {
		if err := WriteFrame(io.Discard, f); err == nil {
			t.Error("invalid outbound frame")
		}
	}
	h := Hello{Version: Version, Session: "a", Token: strings.Repeat("x", 16) + "\xff"}
	if h.validate() == nil {
		t.Error("accepted malformed UTF-8 in credentials")
	}
	for _, tail := range []string{
		`"method":"graph.query"`,
		`"method":"graph.query","params":[]`,
		`"method":"graph.query","params":null`,
		`"method":"graph.query","params":{"x":1,"\u0078":2}`,
		`"method":"graph.query","params":{"x":"\udc00"}`,
		`"method":"\ud800","params":{}`,
		`"method":" graph.query","params":{}`,
		`"method":null,"result":{}`,
		`"error":{"message":"missing code"}`,
		`"error":{"code":null,"message":"missing code"}`,
		`"error":{"code":0,"code":2,"message":"duplicate key"}`,
		`"error":{"Code":0,"message":"wrong case"}`,
		`"error":{"code":1,"message":"x","other":2}`,
	} {
		if _, err := DecodeFrame([]byte(`{"jsonrpc":"2.0","id":1,` + tail + `}`)); !errors.Is(err, errFrame) {
			t.Errorf("accepted %s: %v", tail, err)
		}
	}
	for _, id := range []string{`"` + strings.Repeat("x", 127) + `"`, "9223372036854775808", "-9223372036854775809", `"\ud800"`, "01", "1.0", "1e0"} {
		if _, err := DecodeFrame([]byte(`{"jsonrpc":"2.0","id":` + id + `,"result":true}`)); !errors.Is(err, errFrame) {
			t.Errorf("accepted inbound ID %q: %v", id, err)
		}
		if err := WriteFrame(io.Discard, Frame{JSONRPC: "2.0", ID: json.RawMessage(id), Result: json.RawMessage("true")}); err == nil {
			t.Errorf("accepted outbound ID %q", id)
		}
	}
	for _, id := range []string{`"` + strings.Repeat("x", 126) + `"`, "9223372036854775807", "-9223372036854775808", `"\u003C\u000a\/"`} {
		raw := `{"jsonrpc":"2.0","id":` + id + `,"method":"graph.query","params":{}}`
		f, err := DecodeFrame([]byte(raw))
		if err != nil || string(f.ID) != id {
			t.Fatalf("ID %s became %s: %v", id, f.ID, err)
		}
		var b bytes.Buffer
		if err := WriteFrame(&b, f); err != nil || string(b.Bytes()[4:]) != raw {
			t.Fatalf("lost wire spelling of %s, got %q: %v", id, b.Bytes(), err)
		}
	}
}

func TestFrameLimitsAndTruncation(t *testing.T) {
	const start = `{"jsonrpc":"2.0","id":1,"result":"`
	const end = `"}`
	exact := start + strings.Repeat("x", MaxFrameBytes-len(start)-len(end)) + end
	var b bytes.Buffer
	b.Write(binary.LittleEndian.AppendUint32(nil, MaxFrameBytes))
	b.WriteString(exact)
	f, err := ReadFrame(&b)
	if err != nil || b.Len() != 0 {
		t.Fatal(err)
	}
	if err = WriteFrame(&b, f); err != nil || b.Len() != MaxFrameBytes+4 {
		t.Fatal(b.Len(), err)
	}
	if _, err = DecodeFrame([]byte(exact + " ")); !errors.Is(err, errFrame) {
		t.Fatal(err)
	}
	for i := range 6 {
		raw := b.Bytes()[:i]
		want := io.ErrUnexpectedEOF
		if i == 0 {
			want = io.EOF
		}
		if _, err := ReadFrame(bytes.NewReader(raw)); !errors.Is(err, want) {
			t.Errorf("ReadFrame %d: %v, expected %v", i, err, want)
		}
		_, sink := io.Pipe()
		s := newStream(io.NopCloser(bytes.NewReader(raw)), sink)
		defer s.close()
		if _, err := s.read(); !errors.Is(err, want) {
			t.Errorf("stream %d: %v, expected %v", i, err, want)
		}
	}
}
