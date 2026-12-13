package wasm

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"testing/iotest"
)

func section(dst []byte, id byte, payload ...byte) []byte {
	return append(uleb(append(dst, id), uint32(len(payload))), payload...)
}

func fixture() []byte {
	b := section([]byte(magic), 0, 2, 'q', 'a', 0xff, 0x80)
	b = section(b, 1, 2, 0x60, 0, 0, 0x60, 0, 1, 0x7f)
	b = section(b, 2, 2, 1, 'm', 1, 'f', 0, 0, 1, 'm', 1, 'g', 3, 0x7f, 0)
	b = section(b, 3, 2, 0, 1)
	b = section(b, 4, 1, 0x70, 0, 1)
	b = section(b, 5, 1, 1, 1, 2)
	b = section(b, 6, 4, 0x7f, 0, 0x41, 42, 0x0b, 0x7e, 1, 0x42, 0x7f, 0x0b,
		0x7d, 0, 0x43, 0, 0, 0, 0, 0x0b, 0x7c, 0, 0x44, 0, 0, 0, 0, 0, 0, 0, 0, 0x0b)
	b = section(b, 7, 1, 3, 'r', 'u', 'n', 0, 2)
	b = section(b, 8, 1)
	b = section(b, 9, 1, 0, 0x41, 0, 0x0b, 1, 2)
	b = section(b, 12, 1)
	b = section(b, 10, 2, 4, 0, 0x10, 0, 0x0b, 6, 1, 1, 0x7f, 0x23, 1, 0x0b)
	b = section(b, 11, 1, 0, 0x41, 0, 0x0b, 3, 1, 2, 3)
	return section(b, 0, 1, 'z')
}

func TestGoBuild(t *testing.T) {
	dir := t.TempDir()
	src, dst := filepath.Join(dir, "main.go"), filepath.Join(dir, "main.wasm")
	if err := os.WriteFile(src, []byte("package main\nfunc main(){ println(42) }\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), "go", "build", "-p", "1", "-o", dst, src)
	cmd.Env = append(os.Environ(), "GOOS=js", "GOARCH=wasm", "CGO_ENABLED=0", "GOMAXPROCS=2", "GOPROXY=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v: %s", err, out)
	}
	data, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mod.Encode(), data) || mod.Functions == 0 || mod.Memories == 0 || mod.ImportedFunctions == 0 {
		t.Fatal("Go module round-trip or index counts")
	}
	t.Logf("Go WASM: %d bytes, %d functions including %d imports, %d globals, %d sections", len(data), mod.Functions, mod.ImportedFunctions, len(mod.Globals), len(mod.Sections))
	opts := Options{ExportMemory: true, CountAll: true, Globals: map[uint32]string{}}
	for _, g := range mod.Globals {
		if !g.Imported && (g.Type == "i32" || g.Type == "i64") && g.Value != "" {
			opts.Globals[g.Index] = "-65"
			break
		}
	}
	if len(opts.Globals) == 0 {
		t.Fatal("no numeric global in Go fixture")
	}
	out, undo, err := Rewrite(data, opts)
	if err != nil {
		t.Fatal(err)
	}
	got, err := Inspect(out)
	if err != nil {
		t.Fatal(err)
	}
	if n := int(mod.Functions - mod.ImportedFunctions); len(got.Globals) != len(mod.Globals)+n || len(got.Exports) != len(mod.Exports)+n || got.Functions != mod.Functions {
		t.Fatal("Go index space changed")
	}
	orig, err := undo.Restore(out)
	if err != nil || !bytes.Equal(orig, data) {
		t.Fatalf("Go restore: %v", err)
	}
	validate(t, out, "")
}

func validate(t *testing.T, data []byte, script string) {
	t.Helper()
	exe, err := exec.LookPath("node")
	if err != nil {
		t.Log("optional V8 engine check unavailable")
		return
	}
	cmd := exec.CommandContext(t.Context(), exe, "-e", `const bytes=require("node:fs").readFileSync(0);
    const m=new WebAssembly.Module(bytes);
    const assert=require('node:assert/strict');
    `+script)
	cmd.Stdin = bytes.NewReader(data)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("V8 validation: %v: %s", err, out)
	}
	t.Log("V8 validated the rewritten module")
}

func TestRewriteAndRestore(t *testing.T) {
	data := fixture()
	before := bytes.Clone(data)
	mod, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, mod.Encode()) || len(mod.Sections) != 14 || len(mod.Imports) != 2 || mod.Globals[1].Value != "42" || mod.Globals[2].Value != "-1" || *mod.Start != 1 || mod.Tables != 1 {
		t.Fatalf("bad module: %+v", mod)
	}
	opts := Options{ExportMemory: true, Globals: map[uint32]string{1: "-2147483648", 2: "9223372036854775807", 3: "-1.5", 4: "3.125"}, Count: []uint32{2, 1}}
	patched, undo, err := Rewrite(data, opts)
	if err != nil {
		t.Fatal(err)
	}
	info, err := Inspect(patched)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range opts.Globals {
		if info.Globals[k].Value != v {
			t.Errorf("global %d got %s want %s", k, info.Globals[k].Value, v)
		}
	}
	if !bytes.Equal(before, data) || opts.Count[0] != 2 || len(info.Globals) != 7 || len(info.Exports) != 4 || info.Exports[3].Index != 6 || info.Exports[3].Name != "voodoo.count.2" {
		t.Fatalf("modified source, options or wrong exports: %+v", info)
	}
	var dst bytes.Buffer
	streamUndo, err := RewriteStream(&dst, iotest.OneByteReader(bytes.NewReader(data)), opts)
	if err != nil || !bytes.Equal(patched, dst.Bytes()) {
		t.Fatalf("streaming rewrite: %v", err)
	}
	metadata, err := json.Marshal(streamUndo)
	if err != nil {
		t.Fatal(err)
	}
	var roundTrip Rollback
	if err := json.Unmarshal(metadata, &roundTrip); err != nil {
		t.Fatal(err)
	}
	for _, r := range []*Rollback{undo, &roundTrip} {
		orig, err := r.Restore(patched)
		if err != nil || !bytes.Equal(orig, before) {
			t.Fatalf("restore: %v", err)
		}
		if _, err := r.Restore(before); err == nil {
			t.Fatal("wrong digest accepted")
		}
	}
	validate(t, patched, `let calls=0;
       const e=new WebAssembly.Instance(m,{m:{g:5,f:()=>calls++}}).exports;
       assert.equal(calls,1);
       assert.equal(e["voodoo.count.1"].value,1n);
       assert.equal(e["voodoo.count.2"].value,0n);
       assert.deepEqual([...new Uint8Array(e.memory.buffer,0,3)],[1,2,3]);
       assert.equal(e.run(),-2147483648);
       assert.equal(e.run(),-2147483648);
       assert.equal(e["voodoo.count.2"].value,2n);
    `)
}

func TestMissingSectionsAndBoundaries(t *testing.T) {
	b := section([]byte(magic), 1, 1, 0x60, 0, 0)
	funcs, code := []byte{127}, []byte{127}
	for range 127 {
		funcs = append(funcs, 0)
		code = append(code, 127, 0)
		code = append(code, bytes.Repeat([]byte{1}, 125)...)
		code = append(code, 0x0b)
	}
	b = section(b, 3, funcs...)
	b = section(b, 5, 1, 0, 1)
	b = section(b, 0, 1, 'x')
	b = section(b, 10, code...)
	patched, undo, err := Rewrite(b, Options{ExportMemory: true, CountAll: true})
	if err != nil {
		t.Fatal(err)
	}
	info, err := Inspect(patched)
	if err != nil || len(info.Globals) != 127 || len(info.Exports) != 128 || info.Sections[4].Name != "global" || info.Sections[5].Name != "export" {
		t.Fatalf("inserted sections: %v %+v", err, info.Sections)
	}
	if restored, err := undo.Restore(patched); err != nil || !bytes.Equal(restored, b) {
		t.Fatal("restore inserted sections", err)
	}
	validate(t, patched, "")
	twice, _, err := Rewrite(patched, Options{ExportMemory: true})
	if err != nil || !bytes.Equal(twice, patched) {
		t.Fatal("memory export not idempotent", err)
	}
	if _, _, err := Rewrite(patched, Options{CountAll: true}); err == nil {
		t.Fatal("duplicate counters accepted")
	}
}

func TestStreamAndRollbackFailures(t *testing.T) {
	b := fixture()
	for i := range b {
		src := b[:i]
		_, decodeErr := Decode(src)
		var dst bytes.Buffer
		_, streamErr := RewriteStream(&dst, bytes.NewReader(src), Options{})
		if (decodeErr == nil) != (streamErr == nil) || streamErr == nil && !bytes.Equal(src, dst.Bytes()) {
			t.Fatalf("stream at byte %d: %v vs %v", i, streamErr, decodeErr)
		}
	}
	if _, err := RewriteStream(io.Discard, io.MultiReader(bytes.NewReader(b), iotest.ErrReader(io.ErrUnexpectedEOF)), Options{}); err != io.ErrUnexpectedEOF {
		t.Fatalf("stream error: %v", err)
	}
	patched, undo, err := Rewrite(b, Options{ExportMemory: true, Count: []uint32{2}})
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []Change{{Offset: -1}, {Offset: math.MaxInt}, {Length: math.MaxInt}, {Length: -1}, {Before: []byte{7}}} {
		bad := *undo
		bad.Changes = []Change{change}
		if _, err := bad.Restore(patched); err == nil {
			t.Fatal("accepted invalid undo", change)
		}
	}
	for _, name := range []string{"linking", "reloc.CODE"} {
		object := section(b, 0, append([]byte{byte(len(name))}, name...)...)
		checkRoundTrip(t, object)
		if _, _, err := Rewrite(object, Options{CountAll: true}); err == nil {
			t.Fatal("accepted relocatable object")
		}
	}
}

func TestImportedMemory(t *testing.T) {
	b := section([]byte(magic), 2, 1, 1, 'm', 1, 'b', 2, 0, 1)
	alias := Options{ExportMemory: true, MemoryName: "shared"}
	out, undo, err := Rewrite(b, alias)
	if err != nil {
		t.Fatal(err)
	}
	validate(t, out, `const memory=new WebAssembly.Memory({initial:1});
    assert.equal(new WebAssembly.Instance(m,{m:{b:memory}}).exports.shared,memory);`)
	if restored, err := undo.Restore(out); err != nil || !bytes.Equal(restored, b) {
		t.Fatalf("memory only restore: %v", err)
	}
	checkRoundTrip(t, out)
	if still, _, err := Rewrite(out, Options{ExportMemory: true}); err != nil || !bytes.Equal(still, out) {
		t.Fatal("unexpected extra alias", err)
	}
}

func TestLEB128(t *testing.T) {
	for _, n := range []int64{math.MinInt64, math.MinInt32, -8193, -8192, -65, -64, -1, 0, 63, 64, 127, 128, 8191, 8192, math.MaxInt32, math.MaxInt64} {
		r := reader{data: sleb(nil, n)}
		if got := int64(r.leb(64, true)); got != n || r.err != nil || r.pos != len(r.data) {
			t.Fatalf("signed %d → %x → %d: %v", n, r.data, got, r.err)
		}
		if n >= math.MinInt32 && n <= math.MaxInt32 {
			r.pos = 0
			if got := int64(r.leb(32, true)); got != n || r.err != nil {
				t.Fatalf("signed32 %d: %v", n, r.err)
			}
		}
	}
	for _, n := range []uint32{0, 1, 127, 128, 16383, 16384, math.MaxUint32} {
		r := reader{data: uleb(nil, n)}
		if got := r.u32(); got != n || r.err != nil || r.pos != len(r.data) {
			t.Fatalf("unsigned %d → %x → %d: %v", n, r.data, got, r.err)
		}
	}
	for _, tt := range []struct {
		b      []byte
		signed bool
		bits   uint
	}{
		{[]byte{0x80}, false, 32},
		{[]byte{0x80, 0x80, 0x80, 0x80, 0x10}, false, 32},
		{[]byte{0x80, 0x80, 0x80, 0x80, 0x08}, true, 32},
		{[]byte{0xff, 0xff, 0xff, 0xff, 0x77}, true, 32},
		{append(bytes.Repeat([]byte{0x80}, 9), 2), false, 64},
		{append(bytes.Repeat([]byte{0x80}, 9), 1), true, 64},
	} {
		r := reader{data: tt.b}
		r.leb(tt.bits, tt.signed)
		if r.err == nil {
			t.Errorf("accepted overflowing %x", tt.b)
		}
	}
	padded := append([]byte(magic), 6, 0x8a, 0x80, 0x80, 0x80, 0, 1, 0x7f, 0, 0x41, 0xff, 0xff, 0xff, 0xff, 0x7f, 0x0b)
	checkRoundTrip(t, padded)
	out, undo, err := Rewrite(padded, Options{Globals: map[uint32]string{0: "17"}})
	if err != nil {
		t.Fatal(err)
	}
	if b, err := undo.Restore(out); err != nil || !bytes.Equal(b, padded) {
		t.Fatal("did not restore padded LEBs", err)
	}
}

func TestRejectMalformed(t *testing.T) {
	for i, b := range [][]byte{
		nil, []byte("\x00asm\x02\x00\x00\x00"), append([]byte(magic), 1, 0xff),
		section([]byte(magic), 14, 0), section([]byte(magic), 1, 0, 0),
		section(section([]byte(magic), 2, 0), 1, 0), section(section([]byte(magic), 1, 0), 1, 0),
		section([]byte(magic), 1, 0xff, 0xff, 0xff, 0xff, 0x0f),
		section([]byte(magic), 2, 1, 0, 0, 0xff), section([]byte(magic), 3, 1, 17),
		section([]byte(magic), 4, 1, 0x70, 1, 10, 1), section([]byte(magic), 5, 1, 2, 0),
		section([]byte(magic), 6, 1, 0x7f, 1, 0x42, 0, 0x0b), section([]byte(magic), 7, 1, 1, 'x', 0, 0),
		section([]byte(magic), 8, 0), section([]byte(magic), 9, 1, 0, 0x41, 0, 0x0b, 0),
		section([]byte(magic), 10, 1, 2, 0, 0x0b), section([]byte(magic), 11, 1, 1, 2, 1),
		section([]byte(magic), 12, 1), section([]byte(magic), 0, 1, 0xff),
		section(section([]byte(magic), 5, 1, 0, 1), 11, 1, 0, 0x42, 0, 0x0b, 0),
		section(section([]byte(magic), 4, 1, 0x6f, 0, 1), 9, 1, 0, 0x41, 0, 0x0b, 0),
		section(section([]byte(magic), 4, 1, 0x70, 0, 1), 9, 1, 0, 0x42, 0, 0x0b, 0),
		section([]byte(magic), 5, 1, 1, 0, 0x81, 0x80, 4),
		section(section([]byte(magic), 1, 1, 0x60, 0, 0), 3, 1, 0),
	} {
		if _, err := Decode(b); err == nil {
			t.Errorf("decoded malformed %d %x", i, b)
		}
		if _, err := RewriteStream(io.Discard, bytes.NewReader(b), Options{}); err == nil {
			t.Errorf("streamed malformed %d %x", i, b)
		}
	}
	for i, opts := range []Options{
		{ExportMemory: true, MemoryName: "run"}, {MemoryName: "foo"},
		{Count: []uint32{0}}, {Count: []uint32{3}}, {Count: []uint32{2, 2}},
		{Count: []uint32{1}, CountAll: true}, {Globals: map[uint32]string{0: "42"}},
		{Globals: map[uint32]string{1: "2147483648"}}, {Globals: map[uint32]string{10: "1"}},
		{Globals: map[uint32]string{3: "not-a-number"}},
	} {
		if _, _, err := Rewrite(fixture(), opts); err == nil {
			t.Errorf("accepted invalid options %d", i)
		}
	}
}

func checkRoundTrip(t *testing.T, src []byte) {
	t.Helper()
	mod, err := Decode(src)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(mod.Encode(), src) {
		t.Fatal("opaque section/LEB mismatch")
	}
	got, undo, err := Rewrite(src, Options{})
	if err != nil || len(undo.Changes) != 0 || !bytes.Equal(got, src) {
		t.Fatalf("non-identity rewrite: %v", err)
	}
}

func FuzzRewrite(f *testing.F) {
	f.Add(fixture())
	f.Add([]byte(magic))
	f.Add(append([]byte(magic), 10, 0xff, 0xff, 0xff, 0xff, 0x7f))
	f.Add(section([]byte(magic), 6, 1, 0x7f, 0, 0x41, 0, 0x0b))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > MaxModuleBytes {
			return
		}
		info, err := Inspect(b)
		if err != nil {
			return
		}
		checkRoundTrip(t, b)
		opts := Options{CountAll: info.Functions > info.ImportedFunctions, ExportMemory: info.Memories > 0}
		for _, g := range info.Globals {
			if g.Value != "" {
				opts.Globals = map[uint32]string{g.Index: "-65"}
				break
			}
		}
		out, u, err := Rewrite(b, opts)
		if err != nil {
			return
		}
		if _, err := Inspect(out); err != nil {
			t.Fatal(err)
		}
		restored, err := u.Restore(out)
		if err != nil || !bytes.Equal(restored, b) {
			t.Fatalf("round-trip: %v", err)
		}
	})
}

func BenchmarkWASM(b *testing.B) {
	src := fixture()
	for _, op := range []string{"inspect", "instrument"} {
		b.Run(op, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(src)))
			opts := Options{CountAll: true, ExportMemory: true, Globals: map[uint32]string{1: "128"}}
			for b.Loop() {
				var err error
				if op == "inspect" {
					_, err = Inspect(src)
				} else {
					_, _, err = Rewrite(src, opts)
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
