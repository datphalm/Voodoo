package bench

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/sidecar"
	"voodoo/internal/vdp"
	"voodoo/internal/wasm"
)

func BenchmarkVDP(b *testing.B) {
	req := vdp.Frame{JSONRPC: "2.0", ID: json.RawMessage("42"), Method: vdp.MethodRead, Params: json.RawMessage(`{"node":"lamp","name":"power"}`)}
	var wire bytes.Buffer
	if err := vdp.WriteFrame(&wire, req); err != nil {
		b.Fatal(err)
	}
	b.Run("WriteFrame", func(b *testing.B) {
		b.SetBytes(int64(wire.Len()))
		for b.Loop() {
			if err := vdp.WriteFrame(io.Discard, req); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("ReadFrame", func(b *testing.B) {
		b.SetBytes(int64(wire.Len()))
		var r bytes.Reader
		for b.Loop() {
			r.Reset(wire.Bytes())
			got, err := vdp.ReadFrame(&r)
			if err != nil || got.Method != req.Method || !bytes.Equal(got.Params, req.Params) || !bytes.Equal(got.ID, req.ID) || r.Len() != 0 {
				b.Fatal(got, err)
			}
		}
	})
	b.Run("StdioRPC", func(b *testing.B) {
		bin := filepath.Join(b.TempDir(), "lamp.exe")
		if out, err := exec.CommandContext(b.Context(), "go", "build", "-o", bin, "../../sdk/vdp/go/example").CombinedOutput(); err != nil {
			b.Fatalf("%v: %s", err, out)
		}
		client, err := vdp.Start(b.Context(), bin)
		if err != nil {
			b.Fatal(err)
		}
		defer func() {
			if err := client.Close(); err != nil {
				b.Error(err)
			}
		}()
		ref := graph.CellRef{Node: "lamp", Name: "power"}
		for b.Loop() {
			cell, err := client.Read(b.Context(), ref)
			if err != nil || cell.Name != ref.Name || string(cell.Value) != "false" {
				b.Fatal(cell, err)
			}
		}
	})
}

func BenchmarkWAL(b *testing.B) {
	claim := journal.ResourceClaim{ID: "0", Kind: "bench", Receipt: json.RawMessage("42")}
	b.Run("Append", func(b *testing.B) {
		wal := journal.WALStore{Dir: b.TempDir()}
		if err := wal.Claim(b.Context(), claim); err != nil {
			b.Fatal(err)
		}
		for b.Loop() {
			if err := wal.Claim(b.Context(), claim); err != nil {
				b.Fatal(err)
			}
		}
		b.ReportMetric(float64(b.N)/b.Elapsed().Seconds(), "claims/s")
	})
	b.Run("Recover8", func(b *testing.B) {
		var remaining int
		wal := journal.WALStore{Dir: b.TempDir(), Restore: func(_ context.Context, c journal.ResourceClaim) error {
			remaining--
			if c.ID != strconv.Itoa(remaining) || !bytes.Equal(c.Receipt, claim.Receipt) {
				return errors.New("unexpected claim or restore order")
			}
			return nil
		}}
		for b.Loop() {
			b.StopTimer()
			remaining = 8
			for i := range remaining {
				c := claim
				c.ID = strconv.Itoa(i)
				if err := wal.Claim(b.Context(), c); err != nil {
					b.Fatal(err)
				}
			}
			b.StartTimer()
			report, err := wal.Recover(b.Context())
			if err != nil || len(report.Recovered) != 8 || remaining != 0 || report.Corrupt != 0 {
				b.Fatal(report, err)
			}
		}
		b.ReportMetric(8*float64(b.N)/b.Elapsed().Seconds(), "claims/s")
	})
}

func BenchmarkSidecar(b *testing.B) {
	server, err := sidecar.StartServer(sidecar.Config{DataDir: b.TempDir(), Control: func(*sidecar.Server) sidecar.Control {
		return sidecar.Control{Run: func(_ context.Context, op string, args json.RawMessage) (any, error) {
			if op != "echo" {
				return nil, errors.New("unexpected operation")
			}
			return args, nil
		}}
	}})
	if err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := server.Close(); err != nil {
			b.Error(err)
		}
	}()
	info := server.Info()
	data := json.RawMessage(`{"value":42}`)
	b.Run("PublishIdle", func(b *testing.B) {
		for b.Loop() {
			if n := server.Publish("bench.tick", "bench", data); n != 0 {
				b.Fatal(n)
			}
		}
	})
	b.Run("ControlHTTP", func(b *testing.B) {
		for b.Loop() {
			got, err := sidecar.Call(b.Context(), &info, "echo", data)
			if err != nil || !bytes.Equal(bytes.TrimSpace(got), data) {
				b.Fatal(string(got), err)
			}
		}
	})
}

// internal/wasm rewrites binaries. Use V8 for execution and check the exported
// counter after each batch. Time inside Node excludes the Go/Node pipe.
func BenchmarkWASMInvoke(b *testing.B) {
	node, err := exec.LookPath("node")
	if err != nil {
		b.Skip("install Node for WebAssembly execution")
	}
	patched, _, err := wasm.Rewrite([]byte(getModule), wasm.Options{CountAll: true})
	if err != nil {
		b.Fatal(err)
	}
	const batch = 65536
	const script = `
const fs = require("node:fs");
const mod = new WebAssembly.Module(Buffer.from(process.argv[1], "base64"));
const {get, "voodoo.count.0": count} = new WebAssembly.Instance(mod).exports;
const n = Number(process.argv[2]);
const input = Buffer.alloc(1);
const output = Buffer.alloc(8);
while (fs.readSync(0, input, 0, 1, null)) {
    const before = count.value;
    let sum = 0;
    const start = process.hrtime.bigint();
    for (let i = 0; i < n; i++) sum += get();
    const ns = process.hrtime.bigint() - start;
    if (sum !== 42*n || count.value !== before + BigInt(n)) throw Error("bad invocation");
    output.writeDoubleLE(Number(ns));
    fs.writeSync(1, output);
}`
	cmd := exec.CommandContext(b.Context(), node, "--input-type=commonjs", "-e", script, base64.StdEncoding.EncodeToString(patched), strconv.Itoa(batch))
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		b.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		b.Fatal(err)
	}
	if err = cmd.Start(); err != nil {
		b.Fatal(err)
	}
	defer func() {
		if err := errors.Join(stdin.Close(), cmd.Wait()); err != nil {
			b.Error(err)
		}
	}()
	var ns float64
	run := func() float64 {
		if _, err := stdin.Write([]byte{1}); err != nil {
			b.Fatal(err)
		}
		var elapsed float64
		if err := binary.Read(stdout, binary.LittleEndian, &elapsed); err != nil {
			b.Fatal(err)
		}
		return elapsed
	}
	run()
	for b.Loop() {
		ns += run()
	}
	b.ReportMetric(ns/float64(b.N)/batch, "ns/call")
}
