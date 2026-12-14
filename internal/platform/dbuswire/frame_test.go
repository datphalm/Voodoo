package dbuswire

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

const helloFrame = "l\x01\x00\x01\x00\x00\x00\x00\x01\x00\x00\x00\x6d\x00\x00\x00" +
	"\x01\x01o\x00\x15\x00\x00\x00/org/freedesktop/DBus\x00\x00\x00" +
	"\x02\x01s\x00\x14\x00\x00\x00org.freedesktop.DBus\x00\x00\x00\x00" +
	"\x03\x01s\x00\x05\x00\x00\x00Hello\x00\x00\x00" +
	"\x06\x01s\x00\x14\x00\x00\x00org.freedesktop.DBus\x00\x00\x00\x00"

func TestWireVectors(t *testing.T) {
	hello, err := NewCall(1, busName, busPath, busName, "Hello")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hello.MarshalBinary()
	if err != nil || string(raw) != helloFrame {
		t.Fatalf("Hello %x %v", raw, err)
	}
	prop, err := NewCall(2, ":1.5", rootPath, "org.freedesktop.DBus.Properties", "Get", accessible, "Name")
	if err != nil {
		t.Fatal(err)
	}
	be := Message{Type: returned, Flags: 1, BigEndian: true, Serial: 3, fields: []field{{code: 5, kind: 'u', number: 2}, {code: 7, kind: 's', text: ":1.5"}, {code: 8, kind: 'g', text: "v"}}, Body: appendText([]byte{1, 's', 0, 0}, binary.BigEndian, "Chọn")}
	if name, err := be.stringValue("v"); err != nil || name != "Chọn" {
		t.Fatal(name, err)
	}
	sig := hello
	sig.Type = signal
	var stream bytes.Buffer
	for _, m := range []Message{hello, prop, be, sig} {
		b, err := m.MarshalBinary()
		if err != nil {
			t.Fatal(err)
		}
		stream.Write(b)
		for i := 0; i < len(b); i++ {
			if _, err := Parse(b[:i]); err == nil {
				t.Fatalf("accepted %d of %d bytes", i, len(b))
			}
		}
		got, err := Read(iotest.OneByteReader(&stream))
		if err != nil || got.Serial != m.Serial || got.BigEndian != m.BigEndian || got.header(3).text != m.header(3).text {
			t.Fatalf("%+v: %v", got, err)
		}
		round, err := got.MarshalBinary()
		if err != nil || !bytes.Equal(round, b) {
			t.Fatal("lossy frame", err)
		}
	}
	if _, err := Read(&stream); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
}

func TestRejectBadWire(t *testing.T) {
	for _, path := range []string{"", "relative", "/two//parts", "/trailing/", "/not-valid", "/übersicht"} {
		if _, err := NewCall(1, busName, path, busName, "Hello"); err == nil {
			t.Fatalf("accepted %q", path)
		}
	}
	for _, args := range [][]string{{"\x00"}, {"\xff"}, {strings.Repeat("x", maxBody)}, make([]string, 256)} {
		if _, err := NewCall(1, busName, "/", busName, "Hello", args...); err == nil {
			t.Fatal("accepted invalid argument")
		}
	}
	if _, err := NewCall(1, "", "/", busName, "Hello"); err == nil {
		t.Fatal("missing destination")
	}
	if _, err := (Message{}).MarshalBinary(); err == nil {
		t.Fatal("empty message")
	}
	for _, bad := range []struct {
		offset int
		value  byte
	}{
		{0, '?'}, {1, 6}, {1, 2}, {3, 2}, {7, 0xff}, {8, 0}, {15, 0xff}, {16, 0}, {17, 2}, {18, 's'}, {19, 7}, {20, 100}, {24, 'x'}, {25, 0}, {45, 1}, {46, 1}, {48, 1}, {72, 0xff}, {96, 2}, {127, 1},
	} {
		raw := []byte(helloFrame)
		raw[bad.offset] = bad.value
		if _, err := Parse(raw); err == nil {
			t.Fatalf("accepted mutation at %d", bad.offset)
		}
	}
	for _, bad := range []string{helloFrame[:15], helloFrame[:22], "broken" + helloFrame} {
		if _, err := Read(strings.NewReader(bad)); err == nil {
			t.Fatal("accepted invalid stream")
		}
	}
	for _, extra := range []field{{code: 9, kind: 'u', number: 1}, {code: 10, kind: 'd'}, {code: 1, kind: 'o', text: "/"}} {
		m, _ := NewCall(1, busName, busPath, busName, "Hello")
		m.fields = append(m.fields, extra)
		raw, _ := m.MarshalBinary()
		if _, err := Parse(raw); err == nil {
			t.Fatal("accepted invalid variant", extra)
		}
	}
	for _, data := range [][]byte{nil, {1, 'u', 0, 0}, {1, 's', 0, 0, 1}, {1, 's', 0, 0, 1, 0, 0, 0, 'a', 0, 0}} {
		m := Message{fields: []field{{code: 8, kind: 'g', text: "v"}}, Body: data}
		if _, err := m.stringValue("v"); err == nil {
			t.Fatal("accepted bad string", data)
		}
		if _, err := m.stringValue("s"); err == nil {
			t.Fatal("accepted signature mismatch")
		}
	}
}

func FuzzDBusWire(f *testing.F) {
	f.Add([]byte(helloFrame))
	f.Add([]byte("B\x02\x00\x01"))
	seed := response(3, ":1.4", "a(so)", refs(object{":1.9", rootPath}))
	b, _ := seed.MarshalBinary()
	f.Add(b)
	f.Fuzz(func(t *testing.T, raw []byte) {
		m, err := Parse(raw)
		if err != nil {
			return
		}
		out, err := m.MarshalBinary()
		if err != nil || !bytes.Equal(raw, out) {
			t.Fatalf("frame changed: %v", err)
		}
		switch m.header(8).text {
		case "s", "v":
			_, _ = m.stringValue(m.header(8).text)
		case "a(so)":
			_, _ = m.children(":1.1", 4096)
		}
	})
}
