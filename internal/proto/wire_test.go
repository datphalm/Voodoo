package proto

import (
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func mustHex(t testing.TB, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(strings.ReplaceAll(s, " ", ""))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func roundTrip(t testing.TB, format, enc string, raw []byte) *Document {
	t.Helper()
	d, err := Decode(format, enc, raw)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := json.Marshal(d); err != nil {
		t.Fatal(err)
	}
	got, err := d.Encode()
	if err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("roundtrip failed %x %v", got, err)
	}
	return d
}

func TestNestedProtobuf(t *testing.T) {
	// Unknown max tag, repeated fields, overlong varint, length and key, fixed LE.
	raw := mustHex(t, "f8ffffff0f8100 0a020802 8a008700 088100 12026869 110102030405060708 1dfeffffff 2202ff00")
	d := roundTrip(t, "protobuf", "", raw)
	if d.Root.Children[0].Tag != (1<<29)-1 || d.Root.Children[3].Value != uint64(0x0807060504030201) || d.Root.Children[4].Value != uint64(0xfffffffe) || d.Root.Children[5].Kind != "bytes" {
		t.Fatalf("%+v", d.Root)
	}
	if err := d.Set("1[1].2", json.RawMessage(`"OK"`)); err != nil {
		t.Fatal(err)
	}
	got, err := d.Encode()
	if err != nil || !bytes.Equal(got, bytes.Replace(raw, []byte("hi"), []byte("OK"), 1)) {
		t.Fatalf("lossy edit %x %v", got, err)
	}
	replacement := strings.Repeat("x", 200)
	if err = d.Set("1[1].2", json.RawMessage(`"`+replacement+`"`)); err != nil {
		t.Fatal(err)
	}
	if err = d.Set("1.1", json.RawMessage(`18446744073709551615`)); err != nil {
		t.Fatal(err)
	}
	if err = d.Set("2", json.RawMessage(`5`)); err != nil {
		t.Fatal(err)
	}
	if err = d.Set("3", json.RawMessage(`42`)); err != nil {
		t.Fatal(err)
	}
	got, err = d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	out := roundTrip(t, "proto", "", got)
	if out.Root.Children[1].Children[0].Value != uint64(math.MaxUint64) || out.Root.Children[2].Children[1].Value != replacement || out.Root.Children[3].Value != uint64(5) || out.Root.Children[4].Value != uint64(42) {
		t.Fatal("edited values lost")
	}
	if !bytes.HasPrefix(got, raw[:7]) || !bytes.HasSuffix(got, raw[len(raw)-4:]) {
		t.Fatal("unknown fields mutated")
	}
	for _, bad := range []struct{ path, value string }{{"1", "1"}, {"3", "4294967296"}, {"2", "-1"}, {"2", "null"}, {"1[7]", "3"}, {"1[-1]", "4"}, {"4", `"invalid base64"`}} {
		if err = d.Set(bad.path, []byte(bad.value)); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	after, err := d.Encode()
	if err != nil || !bytes.Equal(got, after) {
		t.Fatal("rejected edit changed payload")
	}
}

func TestMessagePackFamilies(t *testing.T) {
	inputs := []string{
		"00", "7f", "e0", "ff", "c0", "c2", "c3",
		"ccff", "cdffff", "ceffffffff", "cfffffffffffffffff",
		"d080", "d18000", "d280000000", "d38000000000000000",
		"ca7fc00042", "cbfff0000000000000", "ca80000000", "cb3ff0000000000000",
		"a178", "d90178", "da000178", "db0000000178", "a1ff",
		"c401ff", "c50001ff", "c600000001ff",
		"91c0", "dc0001c0", "dd00000001c0",
		"8101c0", "de000101c0", "df0000000101c0",
		"c701ff00", "c80001ff00", "c900000001ff00",
		"d4ff01", "d5ff0102", "d6ff01020304", "d7ff0102030405060708", "d8ff0102030405060708090a0b0c0d0e0f10",
	}
	all := []byte{0xdc, 0, byte(len(inputs))}
	for _, s := range inputs {
		raw := mustHex(t, s)
		d := roundTrip(t, "msgpack", "", raw)
		if d.Root.Kind == "ext" && (d.Root.Ext == nil || *d.Root.Ext != -1) {
			t.Fatal(s)
		}
		for n := 0; n < len(raw); n++ {
			if _, err := Decode("msgpack", "", raw[:n]); err == nil {
				t.Fatalf("accepted truncated %s at %d", s, n)
			}
		}
		all = append(all, raw...)
	}
	d := roundTrip(t, "msgpack", "", all)
	if len(d.Root.Children) != len(inputs) {
		t.Fatal("array length changed")
	}
	if err := d.Set("0", []byte("128")); err != nil {
		t.Fatal(err)
	}
	got, err := d.Encode()
	if err != nil || !bytes.Equal(got, bytes.Join([][]byte{all[:3], {0xcc, 128}, all[4:]}, nil)) {
		t.Fatal("sibling bytes changed", err)
	}
}

func TestMessagePackEdits(t *testing.T) {
	raw := mustHex(t, "df00000003 a161 dc0003 ffc300 a161 d001 a3612e62 d4ff00")
	d := roundTrip(t, "messagepack", "", raw)
	for _, op := range []struct{ path, value string }{{"a.0", "-129"}, {"a.1", "false"}, {"a.2", "18446744073709551615"}, {"/a.b", `"AQID"`}} {
		if err := d.Set(op.path, []byte(op.value)); err != nil {
			t.Fatal(err)
		}
	}
	got, err := d.Encode()
	want := mustHex(t, "df00000003 a161 dc0003 d1ff7f c2 cfffffffffffffffff a161 d001 a3612e62 c703ff010203")
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("edited: %x %v", got, err)
	}
	roundTrip(t, "msgpack", "", got)
	for _, c := range []struct{ from, val, to string }{
		{"ca00000000", "1.5", "ca3fc00000"}, {"cb0000000000000000", "1.5", "cb3ff8000000000000"},
		{"cc01", "256", "cd0100"}, {"d001", "-128", "d080"}, {"d001", "128", "d10080"},
		{"c400", `"AQI="`, "c4020102"}, {"da000161", `"b"`, "da000162"}, {"c0", "null", "c0"},
	} {
		got, err := Edit("msgpack", "", mustHex(t, c.from), "$", []byte(c.val))
		if err != nil || !bytes.Equal(got, mustHex(t, c.to)) {
			t.Fatalf("%s -> %x %v", c.from, got, err)
		}
	}
	long := strings.Repeat("z", 65536)
	got, err = Edit("msgpack", "", []byte{0xa1, 'a'}, "", []byte(`"`+long+`"`))
	if err != nil || !bytes.HasPrefix(got, []byte{0xdb, 0, 1, 0, 0}) || string(got[5:]) != long {
		t.Fatal("str32 promotion failed", err)
	}
}

func TestEncodingAmbiguityAndNoOp(t *testing.T) {
	d := roundTrip(t, "proto", "auto", []byte{0x08, 0x1d})
	if d.Encoding != "identity" {
		t.Fatal("misidentified zlib header")
	}
	nonminimal := []byte{0x08, 0x81, 0}
	d = roundTrip(t, "proto", "identity", nonminimal)
	if err := d.Set("1", []byte("1")); err != nil {
		t.Fatal(err)
	}
	b, err := d.Encode()
	if err != nil || !bytes.Equal(b, nonminimal) {
		t.Fatal("no-op canonicalized wire data", err)
	}
	m := mustHex(t, "8201010102")
	b, err = Edit("msgpack", "", m, "@1", []byte("3"))
	if err != nil || !bytes.Equal(b, mustHex(t, "8201010103")) {
		t.Fatal("duplicate non-string map key", err)
	}
}

func TestCompressedFrames(t *testing.T) {
	raw := mustHex(t, "0a0408011002")
	for _, codec := range []string{"gzip", "deflate", "raw-deflate", "zlib", "permessage-deflate"} {
		t.Run(codec, func(t *testing.T) {
			packed, err := Wrap(codec, raw)
			if err != nil {
				t.Fatal(err)
			}
			if codec == "gzip" {
				var b bytes.Buffer
				w := gzip.NewWriter(&b)
				w.Name = "preserve-me"
				_, _ = w.Write(raw)
				if err = w.Close(); err != nil {
					t.Fatal(err)
				}
				packed = b.Bytes()
			}
			mode := codec
			if codec == "gzip" || codec == "zlib" {
				mode = "auto"
			}
			if codec == "raw-deflate" {
				mode = "deflate"
			}
			d := roundTrip(t, "protobuf", mode, packed)
			if err := d.Set("1.2", []byte("42")); err != nil {
				t.Fatal(err)
			}
			updated, err := d.Encode()
			if err != nil {
				t.Fatal(err)
			}
			got, err := Unwrap(mode, updated)
			if err != nil || !bytes.Equal(got, mustHex(t, "0a040801102a")) {
				t.Fatalf("%x %v", got, err)
			}
		})
	}
}

func TestRejectCorruptionAndLimits(t *testing.T) {
	for _, s := range []string{"00", "0001", "0200", "01", "08", "09ff", "0a02ff", "0a80808080808080808002", "0b", "0c", "0d01", "0e", "808080801001"} {
		if _, err := Decode("proto", "", mustHex(t, s)); err == nil {
			t.Fatalf("bad proto %s", s)
		}
	}
	for _, s := range []string{"c1", "c000", "cb00", "dfffffffff", "ddffffffff", "c6ffffffff", "dbffffffff", "da00014100"} {
		if _, err := Decode("msgpack", "", mustHex(t, s)); err == nil {
			t.Fatalf("bad pack %s", s)
		}
	}
	depth := append(bytes.Repeat([]byte{0x91}, maxDepth+1), 0xc0)
	if _, err := Decode("msgpack", "", depth); err != errLimit {
		t.Fatalf("pack depth %v", err)
	}
	nested := []byte{8, 1}
	for i := 0; i <= maxDepth; i++ {
		nested = append(binary.AppendUvarint([]byte{10}, uint64(len(nested))), nested...)
	}
	if _, err := Decode("proto", "", nested); err != errLimit {
		t.Fatalf("protobuf depth %v", err)
	}
	if _, err := Decode("proto", "", bytes.Repeat([]byte{8, 1}, maxNodes+1)); err != errLimit {
		t.Fatal(err)
	}
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	block := make([]byte, 1<<16)
	for n := 0; n <= MaxBytes; n += len(block) {
		_, _ = z.Write(block)
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := Unwrap("gzip", b.Bytes()); err != errLimit {
		t.Fatal(err)
	}
	if _, err := Unwrap("deflate", []byte{0xde, 0xad}); err == nil {
		t.Fatal("invalid deflate accepted")
	}
}

func BenchmarkWireRoundTrip(b *testing.B) {
	for format, raw := range map[string][]byte{"protobuf": mustHex(b, "0a0708011203616263 1801 2202feff"), "msgpack": mustHex(b, "82a36b6579a56162636465a2696493010203")} {
		b.Run(format, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			for b.Loop() {
				d, err := Decode(format, "", raw)
				if err != nil {
					b.Fatal(err)
				}
				if _, err = d.Encode(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
