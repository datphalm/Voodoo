// Package verify exercises built driver executables with the frozen VDP host.
// The upstream conformance suite itself starts only its own SDK examples.
package verify

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"voodoo/internal/graph"
	host "voodoo/internal/vdp"
)

func frame(body string) string {
	return string(binary.LittleEndian.AppendUint32(nil, uint32(len(body)))) + body
}

func request(id, method, params string) string {
	return frame(fmt.Sprintf("{\"jsonrpc\":\"2.0\",\"id\":%s,\"method\":%q,\"params\":%s}", id, method, params))
}

// Contract checks framing, cleanup paths and cross-checks the driver through
// the real graph registry. The selected cell must be writable at revision zero.
func Contract(t *testing.T, exe string, args []string, id, node, name string, change any) {
	t.Helper()
	ref := graph.CellRef{Node: graph.NodeID(node), Name: name}
	data, err := json.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	t.Run("wire", func(t *testing.T) {
		const token = "0123456789abcdef"
		hello := request("1", "vdp.hello", "{\"session\":\"wave\",\"version\":1,\"token\":\""+token+"\"}")
		run := func(wire string, success bool) *bytes.Buffer {
			t.Helper()
			ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, args...)
			cmd.Env = append(cmd.Environ(), "VOODOO_VDP_SESSION=wave", "VOODOO_VDP_TOKEN="+token)
			cmd.Stdin = iotest.OneByteReader(strings.NewReader(wire))
			var out, logs bytes.Buffer
			cmd.Stdout, cmd.Stderr = &out, &logs
			err := cmd.Run()
			if strings.Contains(out.String(), token) || strings.Contains(logs.String(), token) {
				t.Fatal("session token exposed")
			}
			if ctx.Err() != nil || (err == nil) != success || !success && (cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1) {
				t.Fatalf("driver exit %v, expected success=%v: %s", err, success, logs.String())
			}
			return &out
		}
		check := func(out *bytes.Buffer, wantID string, code int) {
			t.Helper()
			f, err := host.ReadFrame(out)
			if err != nil || string(f.ID) != wantID || (f.Error != nil) != (code != 0) || f.Error != nil && f.Error.Code != code {
				t.Fatalf("ID %s code %d, got id=%s err=%v read=%v", wantID, code, f.ID, f.Error, err)
			}
		}
		empty := func(out *bytes.Buffer) {
			t.Helper()
			if out.Len() != 0 {
				t.Fatalf("%d extra response bytes", out.Len())
			}
		}
		encoded, _ := json.Marshal(ref)
		prefix := "{\"cell\":" + string(encoded) + ",\"value\":" + string(data)

		for _, bad := range []string{request("1", "graph.query", "{}"), strings.Replace(hello, token, "FEDCBA9876543210", 1)} {
			out := run(bad, false)
			check(out, "1", -32001)
			empty(out)
		}
		for _, bad := range []string{"\x00\x00\x00\x00", "\x01\x00\x10\x00", hello[:len(hello)-1], request("1", "graph.query", "{\"x\":1,\"\\u0078\":2}"), request("1", "graph.query", "{\"x\":\"\\udfff\"}")} {
			empty(run(bad, false))
		}
		wire := hello + request("\"灯\"", "unsupported", "{}") + request("2", "state.write", prefix+",\"expected\":null}") +
			request("3", "state.write", prefix+",\"expected\":0.0}") + request("4", "state.read", "{\"node\":\"x\",\"name\":\"y\",\"extra\":1}") +
			request("5", "rollback", "{\"undoId\":\"unknown\"}") + request("6", "vdp.close", "{\"extra\":true}") +
			request("9223372036854775807", "graph.query", "{}") + request("7", "vdp.close", "{}")
		out := run(wire, true)
		check(out, "1", 0)
		check(out, "\"灯\"", -32601)
		for i := 2; i <= 6; i++ {
			check(out, fmt.Sprint(i), -32602)
		}
		check(out, "9223372036854775807", 0)
		check(out, "7", 0)
		empty(out)
		for _, selector := range []string{`{"provider":null}`, `{"css":null}`, `{"attributes":null}`, `{"css":"["}`, `{"kind":"vdp","extra":true}`} {
			out = run(hello+request("2", "graph.query", selector)+request("3", "vdp.close", "{}"), true)
			check(out, "1", 0)
			check(out, "2", -32602)
			check(out, "3", 0)
			empty(out)
		}
		if id == "native" || id == "net" || id == "gfx" || id == "vm" {
			var sub strings.Builder
			sub.WriteString(hello)
			var codes []int
			add := func(method string, params string, want int) {
				sub.WriteString(request(fmt.Sprint(len(codes)+2), method, params))
				codes = append(codes, want)
			}
			for _, filter := range []string{`{}`, `{"selector":null}`, `{"selector":{"kind":null}}`, `{"selector":{},"topics":null}`, `{"selector":{},"topics":[null]}`, `{"selector":{},"cells":[{}]}`} {
				add("state.subscribe", `{"id":"bad","filter":`+filter+"}", -32602)
			}
			for i := range 64 {
				add("state.subscribe", fmt.Sprintf(`{"id":"s%d","filter":{"selector":{}}}`, i), 0)
			}
			add("state.subscribe", `{"id":"overflow","filter":{"selector":{}}}`, -32602)
			add("state.unsubscribe", `{"id":"s0"}`, 0)
			add("state.unsubscribe", `{"id":"s0"}`, -32602)
			add("state.subscribe", `{"id":"s1","filter":{"selector":{}}}`, -32602)
			add("state.subscribe", `{"id":"replacement","filter":{"selector":{}}}`, 0)
			add("vdp.close", "{}", 0)
			out = run(sub.String(), true)
			check(out, "1", 0)
			for i, code := range codes {
				check(out, fmt.Sprint(i+2), code)
			}
			empty(out)
		} else {
			out = run(hello+request("2", "state.subscribe", `{"id":"s","filter":{"selector":{}}}`)+request("3", "state.unsubscribe", `{"id":"s"}`), true)
			check(out, "1", 0)
			check(out, "2", -32601)
			check(out, "3", -32601)
			empty(out)
		}
		for _, tail := range []string{"", "\x01\x02"} {
			out = run(hello+request("2", "state.write", prefix+"}")+tail, tail == "")
			check(out, "1", 0)
			check(out, "2", 0)
			empty(out)
		}
		t.Run("brokenReply", func(t *testing.T) {
			// Confirm the real child is live and a write is pending before
			// removing only the response reader. The request pipe stays open.
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, args...)
			cmd.Env = append(cmd.Environ(), "VOODOO_VDP_SESSION=wave", "VOODOO_VDP_TOKEN="+token)
			in, err := cmd.StdinPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			stdout, err := cmd.StdoutPipe()
			if err != nil {
				t.Fatal(err)
			}
			defer stdout.Close()
			var log bytes.Buffer
			cmd.Stderr = &log
			if err = cmd.Start(); err != nil {
				t.Fatal(err)
			}
			defer func() {
				if cmd.ProcessState == nil {
					_ = in.Close()
					_ = cmd.Wait()
				}
			}()
			if _, err = io.WriteString(in, hello+request("2", "graph.query", "{}")+request("3", "state.write", prefix+"}")); err != nil {
				t.Fatal(err)
			}
			for i := 1; i <= 3; i++ {
				f, err := host.ReadFrame(stdout)
				if err != nil || f.Error != nil || string(f.ID) != fmt.Sprint(i) {
					t.Fatalf("response %d: %v %v", i, err, f.Error)
				}
				if i == 3 {
					var effect graph.Effect
					if json.Unmarshal(f.Result, &effect) != nil || effect.UndoID == "" || !bytes.Equal(effect.Value, data) {
						t.Fatal("missing pending change")
					}
				}
			}
			if err = stdout.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err = io.WriteString(in, request("4", "state.read", string(encoded))); err != nil {
				t.Fatal(err)
			}
			err = cmd.Wait()
			if ctx.Err() != nil || err == nil || cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 ||
				log.Len() == 0 || bytes.Contains(log.Bytes(), []byte(token)) {
				t.Fatalf("expected controlled write failure and immediate cleanup: %v", err)
			}
		})
	})
	t.Run("registry", func(t *testing.T) {
		client, err := host.Start(t.Context(), exe, args...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := client.Close(); err != nil {
				t.Error(err)
			}
		})
		w := client.Welcome()
		if w.Driver != id || w.Version != 1 {
			t.Fatalf("wrong handshake %+v", w)
		}
		seen := map[string]bool{}
		for _, cap := range w.Capabilities {
			if cap.Version != 1 || seen[cap.Name] {
				t.Fatal(cap)
			}
			seen[cap.Name] = true
		}
		for _, method := range []string{"graph.query", "state.read", "state.write", "action.invoke", "rollback"} {
			if !seen[method] {
				t.Error("missing", method)
			}
		}
		if seen["state.subscribe"] != seen["state.unsubscribe"] {
			t.Error("incomplete subscriptions")
		}
		reg := graph.NewRegistry(nil)
		t.Cleanup(func() {
			if err := reg.Close(); err != nil {
				t.Error(err)
			}
		})
		if err := reg.Register(client); err != nil {
			t.Fatal(err)
		}
		nodes, err := reg.Query(t.Context(), graph.Selector{Provider: id, Kind: graph.VDP})
		scoped := ref
		scoped.Node = graph.NodeID(id + "/" + node)
		if err != nil || !slices.ContainsFunc(nodes, func(n graph.Node) bool { return n.ID == scoped.Node }) {
			t.Fatalf("missing %s: %v", scoped.Node, err)
		}
		read := func() graph.StateCell {
			t.Helper()
			cell, err := reg.Read(t.Context(), scoped)
			if err != nil || !cell.Writable || cell.Name != name {
				t.Fatalf("read %+v: %v", cell, err)
			}
			return cell
		}
		first := read()
		if first.Revision != 0 {
			t.Fatalf("initial revision %d", first.Revision)
		}
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				r := ref
				if i%2 == 0 {
					r.Name = "__absent"
				}
				got, err := client.Read(t.Context(), r)
				var rpc *host.RPCError
				if i%2 == 0 && (!errors.As(err, &rpc) || rpc.Code != -32602) || i%2 == 1 && (err != nil || !bytes.Equal(got.Value, first.Value)) {
					t.Errorf("read %d: %s %v", i, got.Value, err)
				}
			})
		}
		wg.Wait()
		write := graph.Write{Cell: scoped, Expected: &first.Revision, Value: data}
		a, err := reg.Write(t.Context(), write)
		if err != nil || !strings.HasPrefix(a.UndoID, id+"/") {
			t.Fatalf("missing scoped receipt %+v: %v", a, err)
		}
		if _, err := reg.Write(t.Context(), write); err == nil {
			t.Fatal("accepted stale revision")
		}
		if current := read(); current.Revision != 1 || !bytes.Equal(current.Value, data) {
			t.Fatalf("after write %+v", current)
		}
		write.Expected = nil
		write.Value = first.Value
		b, err := reg.Write(t.Context(), write)
		if err != nil || a.UndoID == b.UndoID {
			t.Fatalf("second write %+v: %v", b, err)
		}
		if err := reg.Rollback(t.Context(), a.UndoID); err == nil {
			t.Fatal("out of order rollback")
		}
		for _, r := range []string{b.UndoID, a.UndoID} {
			if err := reg.Rollback(t.Context(), r); err != nil {
				t.Fatal(err)
			}
		}
		if err := reg.Rollback(t.Context(), a.UndoID); err == nil {
			t.Fatal("receipt replay")
		}
		if last := read(); last.Revision != 4 || !bytes.Equal(last.Value, first.Value) {
			t.Fatalf("bad restoration: %+v", last)
		}
	})
}
