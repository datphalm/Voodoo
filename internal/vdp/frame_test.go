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
