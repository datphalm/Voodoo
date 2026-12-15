package conformance

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"voodoo/internal/graph"
	host "voodoo/internal/vdp"
	sdk "voodoo/sdk/vdp/go"
)

const (
	hello      = "\x70\000\000\000" + `{"jsonrpc":"2.0","id":1,"method":"vdp.hello","params":{"version":1,"session":"demo","token":"0123456789abcdef"}}`
	query      = "\x3f\000\000\000" + `{"jsonrpc":"2.0","id":"☀","method":"graph.query","params":{}}`
	closeFrame = "\x39\000\000\000" + `{"jsonrpc":"2.0","id":2,"method":"vdp.close","params":{}}`
)

func frame(body string) string {
	return string(binary.LittleEndian.AppendUint32(nil, uint32(len(body)))) + body
}

func TestVectors(t *testing.T) {
	for _, wire := range []string{hello, query, closeFrame} {
		input := bytes.NewBufferString(wire)
		f, err := host.ReadFrame(iotest.OneByteReader(input))
		if err != nil || input.Len() != 0 {
			t.Fatal(f, err, input.Len())
		}
		var output bytes.Buffer
		if err := host.WriteFrame(&output, f); err != nil || output.String() != wire {
			t.Fatal(err, output.String())
		}
	}
	t.Setenv("VOODOO_VDP_SESSION", "demo")
	t.Setenv("VOODOO_VDP_TOKEN", "0123456789abcdef")
	for _, end := range []string{"", closeFrame, "\x01\x00"} {
		var output bytes.Buffer
		calls, restored := 0, 0
		err := sdk.Serve(iotest.OneByteReader(strings.NewReader(hello+query+end)), &output, "demo", []string{host.MethodQuery},
			func(method string, p sdk.Object) (any, error) {
				calls++
				if method != host.MethodQuery || len(p) != 0 {
					t.Fatal(method, p)
				}
				if err := sdk.Emit(&output, "1", sdk.Object{"topic": "sample"}); err != nil {
					t.Fatal(err)
				}
				return []string{}, nil
			}, func() error { restored++; return nil })
		if (err != nil) != (end == "\x01\x00") || calls != 1 || restored != 1 {
			t.Fatal(err, calls, restored)
		}
		for _, id := range []string{"1", "", `"☀"`} {
			f, err := host.ReadFrame(&output)
			if err != nil || string(f.ID) != id || id == "" && f.Method != host.MethodEvent {
				t.Fatal(err, f)
			}
		}
		if end == closeFrame {
			f, err := host.ReadFrame(&output)
			if err != nil || string(f.Result) != "{}" {
				t.Fatal(err, f)
			}
		}
		if output.Len() != 0 {
			t.Fatal("unframed bytes")
		}
	}
}

type shortReply struct{ writes int }

func (w *shortReply) Write(p []byte) (int, error) {
	w.writes++
	if w.writes > 1 { // The welcome and each reply are single framed writes.
		return 0, nil
	}
	return len(p), nil
}

func TestFailedRepliesRestore(t *testing.T) {
	t.Setenv("VOODOO_VDP_SESSION", "demo")
	t.Setenv("VOODOO_VDP_TOKEN", "0123456789abcdef")
	for _, result := range []any{false, strings.Repeat("x", sdk.MaxFrame), make(chan struct{})} {
		restored := 0
		err := sdk.Serve(strings.NewReader(hello+query), &shortReply{}, "demo", nil,
			func(string, sdk.Object) (any, error) { return result, nil }, func() error { restored++; return nil })
		if err == nil || restored != 1 || result == false && !errors.Is(err, io.ErrShortWrite) {
			t.Fatal(restored, err)
		}
	}
}

func TestJournal(t *testing.T) {
	var j sdk.Journal
	if _, err := j.Save(nil); !errors.Is(err, sdk.Invalid) {
		t.Fatal("accepted a missing inverse")
	}
	var order []int
	for i := range 4096 {
		_, err := j.Save(func() error { order = append(order, i); return nil })
		if err != nil {
			t.Fatal(err)
		}
	}
	if _, err := j.Save(func() error { return nil }); err == nil {
		t.Fatal("missing journal cap")
	}
	if _, err := j.Rollback("1"); err == nil {
		t.Fatal("out-of-order undo accepted")
	}
	if err := j.Restore(); err != nil || len(order) != 4096 {
		t.Fatal(err, len(order))
	}
	for i, n := range order {
		if n != 4095-i {
			t.Fatal(i, n)
		}
	}
	if err := j.Restore(); err != nil || len(order) != 4096 {
		t.Fatal(err)
	}
	sentinel := errors.New("externally edited")
	count := 0
	id, err := j.Save(func() error {
		count++
		if count == 1 {
			return sentinel
		}
		return nil
	})
	if err != nil || !errors.Is(j.Restore(), sentinel) {
		t.Fatal("lost restore failure", err)
	}
	if _, err = j.Rollback(id); err != nil || count != 2 {
		t.Fatal(err, count)
	}
}

func tool(t *testing.T, names ...string) string {
	t.Helper()
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	if os.Getenv("VOODOO_SDK_REQUIRED") == "1" {
		t.Fatalf("missing required SDK tool %v", names)
	}
	t.Skipf("optional SDK tool %v missing", names)
	return ""
}

func command(t *testing.T, language string, probe bool) []string {
	t.Helper()
	dir := t.TempDir()
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	bin := filepath.Join(dir, "lamp"+suffix)
	var args []string
	source := func(example, ext string) string {
		if probe {
			return "testdata/probe." + ext
		}
		return example
	}
	switch language {
	case "Go":
		args = []string{"go", "build", "-o", bin, "../go/example"}
	case "Python":
		file := source("../python/example.py", "py")
		// The Windows Store can install a python3.exe alias without an interpreter.
		if runtime.GOOS == "windows" {
			return []string{tool(t, "python", "python3"), "-B", "-E", "-S", file}
		}
		return []string{tool(t, "python3", "python"), "-B", "-E", "-S", file}
	case "TypeScript":
		return []string{tool(t, "node"), source("../ts/example.mts", "mts")}
	case "Rust":
		if probe {
			args = []string{tool(t, "rustc"), "--edition=2021", "testdata/probe.rs", "-o", bin}
			break
		}
		args = []string{tool(t, "cargo"), "build", "--offline", "--locked", "-j", "1", "--example", "lamp", "--manifest-path", "../rust/Cargo.toml", "--target-dir", dir}
		bin = filepath.Join(dir, "debug", "examples", "lamp"+suffix)
	case "C++20":
		args = []string{tool(t, "g++", "clang++", "c++"), "-std=c++20", "-Wall", "-Wextra", "-pedantic-errors", source("../cpp/example.cpp", "cpp"), "-o", bin}
	default:
		t.Fatal(language)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
	defer cancel()
	if b, err := exec.CommandContext(ctx, args[0], args[1:]...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", language, err, b)
	}
	return []string{bin}
}

func TestSDKs(t *testing.T) {
	for _, language := range []string{"Go", "Python", "TypeScript", "Rust", "C++20"} {
		t.Run(language, func(t *testing.T) {
			cmd := command(t, language, false)
			checkDriver(t, cmd)
			if language != "Go" { // Go callbacks run in-process in TestVectors and TestFailedRepliesRestore.
				t.Run("callbacks", func(t *testing.T) { checkCallbacks(t, command(t, language, true)) })
			}
		})
	}
}

func checkDriver(t *testing.T, cmd []string) {
	t.Run("wire", func(t *testing.T) { checkWire(t, cmd) })
	t.Run("bounds", func(t *testing.T) { checkBounds(t, cmd) })
	t.Run("pipeline", func(t *testing.T) { checkPipeline(t, cmd) })
	t.Run("receipts", func(t *testing.T) { checkReceipts(t, cmd) })
	t.Run("registry", func(t *testing.T) { checkRegistry(t, cmd) })
}

func runSDK(t *testing.T, cmd []string, input io.Reader, success bool) *bytes.Buffer {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	c := exec.CommandContext(ctx, cmd[0], cmd[1:]...)
	c.Env = append(c.Environ(), "VOODOO_VDP_SESSION=demo", "VOODOO_VDP_TOKEN=0123456789abcdef")
	c.Stdin = input
	var out, logs bytes.Buffer
	c.Stdout, c.Stderr = &out, &logs
	err := c.Run()
	if strings.Contains(logs.String(), "0123456789abcdef") || bytes.Contains(out.Bytes(), []byte("0123456789abcdef")) {
		t.Fatal("driver leaked the session token")
	}
	if ctx.Err() != nil || (err == nil) != success || !success && (!errors.As(err, new(*exec.ExitError)) || c.ProcessState.ExitCode() != 1) {
		t.Fatalf("process outcome %v (want success %t), stderr %s", err, success, &logs)
	}
	return &out
}

func checkWire(t *testing.T, cmd []string) {
	run := func(input string, success bool) *bytes.Buffer {
		t.Helper()
		return runSDK(t, cmd, strings.NewReader(input), success)
	}
	nested := frame(`{"params":{"css":"button[title=\"{}\"]","attributes":{"x":[false,null,2.1e-4,{"s":"\ud83d\udca1"}]}},"method":"graph.query","id":9223372036854775807,"jsonrpc":"2.0"}`)
	out := runSDK(t, cmd, iotest.OneByteReader(strings.NewReader(hello+query+nested+closeFrame)), true)
	for _, id := range []string{"1", `"☀"`, "9223372036854775807", "2"} {
		f, err := host.ReadFrame(out)
		if err != nil || string(f.ID) != id || f.Error != nil {
			t.Fatalf("ID %s: %v %s %v", id, err, f.ID, f.Error)
		}
	}
	if out.Len() != 0 {
		t.Fatal("unexpected extra frames")
	}
	for _, bad := range []string{query, frame(strings.Replace(hello[4:], `"version":1`, `"version":1.00000000000000001`, 1)),
		strings.Replace(hello, "abcdef", "ABCDEF", 1), strings.Replace(hello, `"demo"`, `"fake"`, 1)} {
		out = run(bad+query, false)
		f, err := host.ReadFrame(out)
		if err != nil || f.Error == nil || f.Error.Code != -32001 || out.Len() != 0 {
			t.Fatal("authentication", f, err)
		}
	}
	for _, bad := range []string{"\000\000\000\000", hello[:len(hello)-1],
		frame(strings.Replace(hello[4:], `"id":1`, `"id":1,"\u0069d":2`, 1)),
		frame(strings.Replace(hello[4:], `"demo"`, "\"\xffemo\"", 1)),
		frame(strings.Replace(hello[4:], `"id":1`, `"id":null`, 1)),
		frame(hello[4:] + "{}")} {
		if out = run(bad, false); out.Len() != 0 {
			t.Fatalf("malformed frame yielded %q", out)
		}
	}
	out = run(hello, true)
	if _, err := host.ReadFrame(out); err != nil || out.Len() != 0 {
		t.Fatal("EOF", err)
	}
}

func checkRegistry(t *testing.T, cmd []string) {
	ctx := t.Context()
	d, err := host.Start(ctx, cmd[0], cmd[1:]...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	w := d.Welcome()
	var methods []string
	for _, c := range w.Capabilities {
		if c.Version != 1 {
			t.Fatal(c)
		}
		methods = append(methods, c.Name)
	}
	if w.Driver != "demo" || w.Version != 1 || !slices.Equal(methods, []string{host.MethodQuery, host.MethodRead, host.MethodWrite, host.MethodRollback}) {
		t.Fatal(w)
	}
	reg := graph.NewRegistry(nil)
	t.Cleanup(func() {
		if err := reg.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := reg.Register(d); err != nil {
		t.Fatal(err)
	}
	nodes, err := reg.Query(ctx, graph.Selector{CSS: "switch[kind=vdp]"})
	ref := graph.CellRef{Node: "demo/lamp", Name: "power"}
	if err != nil || len(nodes) != 1 || nodes[0].ID != ref.Node || len(nodes[0].Cells) != 1 || nodes[0].Cells[0].Name != ref.Name {
		t.Fatal(nodes, err)
	}
	read := func(value string, rev uint64) {
		t.Helper()
		c, err := reg.Read(ctx, ref)
		if err != nil || c.Revision != rev || c.Name != ref.Name || !c.Writable || string(c.Value) != value {
			t.Fatal(c, err)
		}
	}
	read("false", 0)
	t.Run("concurrent", func(t *testing.T) { checkConcurrent(t, d) })
	zero := uint64(0)
	change := graph.Write{Cell: ref, Value: json.RawMessage("true"), Expected: &zero}
	a, err := reg.Write(ctx, change)
	if err != nil || !strings.HasPrefix(a.UndoID, "demo/") || string(a.Value) != "true" {
		t.Fatal(a, err)
	}
	read("true", 1)
	var rpc *host.RPCError
	if _, err = reg.Write(ctx, change); !errors.As(err, &rpc) || rpc.Code != -32602 {
		t.Fatal("stale write", err)
	}
	change.Expected = nil
	change.Value = json.RawMessage(`"false"`)
	if _, err = reg.Write(ctx, change); !errors.As(err, &rpc) || rpc.Code != -32602 {
		t.Fatal("invalid value", err)
	}
	change.Value = json.RawMessage("false")
	b, err := reg.Write(ctx, change)
	if err != nil || b.UndoID == a.UndoID {
		t.Fatal(b, err)
	}
	if err = reg.Rollback(ctx, a.UndoID); err == nil {
		t.Fatal("out of order accepted")
	}
	read("false", 2)
	if err = reg.Rollback(ctx, b.UndoID); err != nil {
		t.Fatal(err)
	}
	read("true", 3)
	if err = reg.Rollback(ctx, a.UndoID); err != nil {
		t.Fatal(err)
	}
	read("false", 4)
	if err = reg.Rollback(ctx, a.UndoID); err == nil {
		t.Fatal("replayed receipt accepted")
	}
	if _, err = reg.Invoke(ctx, graph.Action{Node: ref.Node, Name: "missing"}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	change.Value = json.RawMessage("true")
	if _, err = reg.Write(ctx, change); err != nil {
		t.Fatal(err)
	}
	if err = reg.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-d.Done():
	default:
		t.Fatal("driver still running")
	}
}
