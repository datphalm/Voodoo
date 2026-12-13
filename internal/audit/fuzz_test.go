package audit_test

import (
	"bytes"
	"encoding/binary"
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
)

func FuzzWASM(f *testing.F) {
	const header = "\x00asm\x01\x00\x00\x00"
	f.Add([]byte(header))
	f.Add([]byte(header + "\x01\x04\x01\x60\x00\x00\x03\x02\x01\x00\x05\x03\x01\x00\x01\x0a\x04\x01\x02\x00\x0b"))
	f.Add([]byte(header + "\x00\x82\x00\x01x\x06\x06\x01\x7f\x00\x41\x2a\x0b"))
	f.Fuzz(func(t *testing.T, src []byte) {
		m, err := wasm.Decode(src)
		if err != nil {
			return
		}
		if !bytes.Equal(src, m.Encode()) {
			t.Fatal("module framing changed")
		}
		opts := wasm.Options{CountAll: m.Functions > m.ImportedFunctions, ExportMemory: m.Memories > 0}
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
	})
}

func FuzzProtobuf(f *testing.F) {
	f.Add([]byte{8, 0x81, 0, 8, 2, 0x12, 2, 8, 1}, "1[1]")
	f.Add([]byte{0x0a, 2, 8, 1, 0x15, 3, 0, 0, 0}, "1.1")
	f.Add([]byte{0x0a, 0xff, 0xff, 0xff, 0xff, 0x0f}, "1")
	fuzzWire(f, "protobuf")
}

func FuzzMessagePack(f *testing.F) {
	f.Add([]byte{0x82, 0xa1, 'x', 0x91, 1, 0xa1, 'x', 2}, "x.0")
	f.Add([]byte{0x93, 0xd0, 0xff, 0xd4, 1, 0, 0xca, 0x7f, 0xc0, 0, 1}, "/0")
	f.Add([]byte{0xdf, 0xff, 0xff, 0xff, 0xff}, "$")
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
		value := []byte("16385")
		if doc.Set(path, value) != nil {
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
	f.Add(append(binary.LittleEndian.AppendUint32(nil, uint32(len(request))), request...))
	f.Add([]byte(`{"jsonrpc":"2.0","id":"&&&&&&&&&&&&&&&&&&&&&&&&","result":null}`))
	f.Add([]byte(`{"jsonrpc":"2.0","id":-1,"error":{"code":-1,"message":"rejected"}}`))
	f.Add([]byte(`{"jsonrpc":"2.0","method":"event","method":"other"}`))
	f.Fuzz(func(t *testing.T, src []byte) {
		frame, err := vdp.DecodeFrame(src)
		if err != nil {
			r := bytes.NewReader(src)
			if frame, err = vdp.ReadFrame(r); err != nil {
				return
			}
			if n := binary.LittleEndian.Uint32(src); n == 0 || n > vdp.MaxFrameBytes || int(n)+4 != len(src)-r.Len() {
				t.Fatal("frame length disagrees with consumed bytes")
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
