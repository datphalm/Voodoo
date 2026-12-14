package audit_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	"voodoo/internal/modpkg"
	"voodoo/internal/proto"
	"voodoo/internal/sandbox"
	"voodoo/internal/vdp"
	"voodoo/internal/wasm"
	"voodoo/internal/wish"
)

func FuzzWASM(f *testing.F) {
	const header = "\x00asm\x01\x00\x00\x00"
	f.Add([]byte(header))
	f.Add([]byte(header + "\x01\x04\x01\x60\x00\x00\x03\x02\x01\x00\x05\x03\x01\x00\x01\x0a\x04\x01\x02\x00\x0b"))
	f.Add([]byte(header + "\x00\x82\x00\x01x\x06\x06\x01\x7f\x00\x41\x2a\x0b"))
	f.Add([]byte(header + "\x06\x06\x01\x7e\x00\x42\x7f\x0b"))
	f.Add([]byte(header + "\x0a\xff\xff\xff\xff\x7f"))
	f.Fuzz(func(t *testing.T, src []byte) {
		// Keep mutating sections even when a mutation destroys the magic.
		if !bytes.HasPrefix(src, []byte(header)) && len(src) <= wasm.MaxModuleBytes-len(header) {
			src = append([]byte(header), src...)
		}
		m, err := wasm.Decode(src)
		if err != nil {
			return
		}
		if !bytes.Equal(src, m.Encode()) {
			t.Fatal("module framing changed")
		}
		opts := wasm.Options{CountAll: m.Functions > m.ImportedFunctions, ExportMemory: m.Memories > 0}
		for _, g := range m.Globals {
			if g.Value != "" {
				opts.Globals = map[uint32]string{g.Index: "128"}
				break
			}
		}
		patched, undo, err := wasm.Rewrite(src, opts)
		var stream bytes.Buffer
		rollback, streamErr := wasm.RewriteStream(&stream, iotest.HalfReader(bytes.NewReader(src)), opts)
		if (err == nil) != (streamErr == nil) {
			t.Fatalf("rewrite disagreement: %v vs %v", err, streamErr)
		}
		if err != nil {
			return
		}
		if !bytes.Equal(patched, stream.Bytes()) || !reflect.DeepEqual(undo, rollback) {
			t.Fatal("streamed patch or rollback differs")
		}
		if _, err := wasm.Inspect(patched); err != nil {
			t.Fatal(err)
		}
		if restored, err := rollback.Restore(patched); err != nil || !bytes.Equal(src, restored) {
			t.Fatalf("restore: %v", err)
		}
		patched[len(patched)-1] ^= 1
		if _, err := rollback.Restore(patched); err == nil {
			t.Fatal("rollback accepted changed bytes")
		}
	})
}

func FuzzProtobuf(f *testing.F) {
	f.Add([]byte{8, 0x81, 0, 8, 2, 0x12, 2, 8, 1}, "1[1]")
	f.Add([]byte{0x0a, 2, 8, 1, 0x15, 3, 0, 0, 0}, "1.1")
	f.Add([]byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0x0f}, "1")
	f.Add([]byte{0x8a, 0, 0x83, 0, 8, 0x81, 0, 8, 3}, "1.1")
	f.Add([]byte{8, 0x80}, "1[18446744073709551616]")
	fuzzWire(f, "protobuf")
}

func FuzzMessagePack(f *testing.F) {
	f.Add([]byte{0x82, 0xa1, 'x', 0x91, 1, 0xa1, 'x', 2}, "x.0")
	f.Add([]byte{0x93, 0xd0, 0xff, 0xd4, 1, 0, 0xca, 0x7f, 0xc0, 0, 1}, "/0")
	f.Add([]byte{0xdf, 0xff, 0xff, 0xff, 0xff}, "$")
	f.Add([]byte{0x81, 0xa3, 'a', '/', 'b', 0xe0}, "/a~1b")
	f.Add([]byte{0xde, 0, 1, 42, 0xcc, 255}, "@0")
	f.Add(append(bytes.Repeat([]byte{0x91}, 49), 0xc0), "0")
	fuzzWire(f, "msgpack")
}

func fuzzWire(f *testing.F, format string) {
	f.Fuzz(func(t *testing.T, src []byte, path string) {
		doc, err := proto.Decode(format, "identity", src)
		if err != nil {
			return
		}
		if encoded, err := doc.Encode(); err != nil || !bytes.Equal(src, encoded) {
			t.Fatalf("wire round-trip: %v", err)
		}
		if _, err := json.Marshal(doc); err != nil {
			t.Fatalf("wire inspection: %v", err)
		}
		value := []byte("16385")
		if doc.Set(path, value) != nil {
			if got, err := doc.Encode(); err != nil || !bytes.Equal(got, src) {
				t.Fatalf("rejected edit changed payload: %v", err)
			}
			return
		}
		edited, err := doc.Encode()
		if err != nil {
			t.Fatal(err)
		}
		again, err := proto.Edit(format, "identity", edited, path, value)
		if err != nil || !bytes.Equal(edited, again) {
			t.Fatalf("repeated edit: %v", err)
		}
	})
}

func FuzzVDP(f *testing.F) {
	request := []byte(`{"jsonrpc":"2.0","id":3,"method":"graph.query","params":{"limit":1}}`)
	f.Add(request)
	framed := append(binary.LittleEndian.AppendUint32(nil, uint32(len(request))), request...)
	f.Add(framed)
	f.Add(framed[:len(framed)-1])
	f.Add(append(bytes.Clone(framed), framed...))
	f.Add(binary.LittleEndian.AppendUint32(nil, vdp.MaxFrameBytes+1))
	f.Add([]byte(`{"jsonrpc":"2.0","id":"雪🎯","method":"graph.read","params":{}}`))
	f.Add([]byte(`{"jsonrpc":"2.0","id":"&&&&&&&&&&&&&&&&&&&&&&&&","result":null}`))
	f.Add([]byte(`{"jsonrpc":"2.0","id":-1,"error":{"code":-1,"message":"rejected"}}`))
	f.Add([]byte(`{"jsonrpc":"2.0","method":"event","method":"other"}`))
	f.Fuzz(func(t *testing.T, src []byte) {
		frame, err := vdp.DecodeFrame(src)
		if err != nil {
			r := bytes.NewReader(src)
			frame, err = vdp.ReadFrame(iotest.HalfReader(r))
			var n uint32
			if len(src) >= 4 {
				n = binary.LittleEndian.Uint32(src)
			}
			if n == 0 || n > vdp.MaxFrameBytes || int(n) > len(src)-4 {
				if err == nil {
					t.Fatal("accepted invalid length or truncated frame")
				}
				return
			}
			end := 4 + int(n)
			want, decodeErr := vdp.DecodeFrame(src[4:end])
			if r.Len() != len(src)-end || (err == nil) != (decodeErr == nil) || err == nil && !reflect.DeepEqual(want, frame) {
				t.Fatal("framed and raw decoders disagree or consumed next frame")
			}
			if err != nil {
				return
			}
		}
		var first, second bytes.Buffer
		if err := vdp.WriteFrame(&first, frame); err != nil {
			t.Fatal(err)
		}
		reader := bytes.NewReader(first.Bytes())
		got, err := vdp.ReadFrame(iotest.HalfReader(reader))
		if err != nil || reader.Len() != 0 {
			t.Fatalf("read own frame: %v, trailing bytes: %d", err, reader.Len())
		}
		if err := vdp.WriteFrame(&second, got); err != nil || !bytes.Equal(first.Bytes(), second.Bytes()) {
			t.Fatalf("unstable framing: %v", err)
		}
	})
}

func FuzzManifest(f *testing.F) {
	bundle, err := wish.Compile(f.Context(), wish.Spec{
		ID: "review", Target: "chrome", Action: "bus.publish", Topic: "review.ready", Value: []byte(`{"state":"✓"}`),
	}, nil)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(bundle.Manifest)
	f.Add([]byte("[mod]\nid='m'\nschema=3\n"))
	f.Add([]byte("[mod]\nid='m'\nschema=3\ncapabilities=['net:host']\n[rules.x]\ntrigger='apply'\naction='uia.attach'\n"))
	for _, id := range []string{"live-api-bridge", "multiverse-sandbox", "cross-app-graft"} {
		src, err := os.ReadFile("../../mods/" + id + "/mod.toml")
		if err != nil {
			f.Fatal(err)
		}
		if m, err := modpkg.ParseManifest(src); err != nil || m.Mod.ID != id || m.Mod.Schema != 3 {
			f.Fatalf("%s: %v", id, err)
		}
		f.Add(src)
	}
	f.Add([]byte("[mod]\nid='qa'\nschema=3\npriority=-1\n[drivers.local]\ntransport='stdio'\ncommand='local'\n"))
	f.Fuzz(func(t *testing.T, src []byte) {
		m, err := modpkg.ParseManifest(src)
		if err != nil {
			return
		}
		again, err := modpkg.ParseManifest(src)
		if err != nil || !reflect.DeepEqual(m, again) {
			t.Fatalf("non-deterministic manifest: %v", err)
		}
		if _, err := sandbox.NewGate(m.Mod.Schema, m.Mod.Capabilities); err != nil {
			t.Fatalf("parser and gate disagree: %v", err)
		}
		calls := 0
		err = wish.Verify(t.Context(), src, nil, func(_ context.Context, topic string, data json.RawMessage) error {
			if topic == "" || !json.Valid(data) {
				t.Fatal("verified invalid bus payload")
			}
			calls++
			return nil
		})
		if err != nil && calls != 0 || err == nil && calls != 1 {
			t.Fatalf("wish verification: %v, published %d times", err, calls)
		}
	})
}

func FuzzCapability(f *testing.F) {
	for _, token := range []string{"DOM", "graph", "net:EXAMPLE.test", "net:127.0.0.1", "net:::1", "net:*", "net:user@host"} {
		f.Add(token)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		token, err := sandbox.ParseCapability(raw)
		gate, gateErr := sandbox.NewGate(3, []string{raw})
		if err != nil {
			if !errors.Is(gateErr, sandbox.ErrDenied) {
				t.Fatal("invalid capability granted")
			}
			return
		}
		canonical, err := sandbox.ParseCapability(token)
		if err != nil || canonical != token || gateErr != nil || gate.Require(token) != nil {
			t.Fatal("grant and canonical token disagree")
		}
		if !errors.Is(gate.Require(token+"x"), sandbox.ErrDenied) {
			t.Fatal("grant matched an unrelated token")
		}
		if host, ok := strings.CutPrefix(token, "net:"); ok {
			if err := gate.CheckURL("https://" + net.JoinHostPort(host, "443") + "/"); err != nil {
				t.Fatalf("canonical URL denied: %v", err)
			}
			if !errors.Is(gate.CheckURL("https://other."+host+"/"), sandbox.ErrDenied) {
				t.Fatal("net grant matched a subdomain")
			}
		}
	})
}
