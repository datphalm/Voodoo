//go:build windows && amd64

// Package drivers_test tests the existing CLI, MCP server and event bus against
// all four providers in one private workspace. No installed Sidecar is used.
package drivers_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
	"voodoo/internal/vdp"
)

func privateDir(t *testing.T, base string) string {
	t.Helper()
	abs, err := filepath.Abs(base)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(abs, "e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	return dir
}

func build(t *testing.T, name, backend string) string {
	t.Helper()
	path := name
	dir := privateDir(t, filepath.Join(path, "testdata", "fixture"))
	args := []string{"-NoProfile", "-NonInteractive", "-File", "./build.ps1", "-TestRun", filepath.Base(dir)}
	if backend != "" {
		args = append(args, "-Backend", backend)
	}
	cmd := exec.CommandContext(t.Context(), "powershell.exe", args...)
	cmd.Dir = path
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("building %s: %v\n%s", name, err, out)
	}
	return filepath.Join(dir, "voodoo-driver-"+name+".exe")
}

func isolatedHost(t *testing.T, profile string) *sidecar.Server {
	t.Helper()
	t.Setenv("LOCALAPPDATA", profile)
	if target.DataDir() != filepath.Join(profile, "voodoo") {
		t.Fatal("data directory is not isolated")
	}
	root, err := target.OpenPrivateDir(target.DataDir(), ".", true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	sc, err := sidecar.StartServer(sidecar.Config{Port: 0, DataDir: target.DataDir(), Control: session.New})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := sc.Close(); err != nil {
			t.Error(err)
		}
	})
	// Match ServeForeground's private discovery file while binding directly
	// to :0. No default port, user profile, or detached host is required.
	info := sc.Info()
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if err = target.WritePrivate(root, "sidecar.json", raw); err != nil {
		t.Fatal(err)
	}
	active, _ := sidecar.Active(t.Context())
	if active == nil || active.ControlToken != info.ControlToken || active.PID != os.Getpid() {
		t.Fatal("private CLI discovery failed")
	}
	return sc
}

// Both views of each event must agree on workspace ordering. The legacy
// socket exposes just the sequence, the opt-in socket a fixed metadata set.
func subscribe(t *testing.T, sc *sidecar.Server) func(string, uint64) {
	t.Helper()
	info := sc.Info()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	header := make(http.Header)
	header.Set("X-Voodoo-Token", info.Token)
	topics := []string{"native.rollback", "net.trace", "gfx.swap", "vm.mutate", "vm.watch"}
	var peers []*websocket.Conn
	for _, suffix := range []string{"", "?driverEvents=1"} {
		bus, _, err := websocket.Dial(ctx, info.WSURL+"/ws/bus"+suffix, &websocket.DialOptions{HTTPHeader: header})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = bus.CloseNow() })
		peers = append(peers, bus)
		// The last topic is unique to this peer, so the topic count is a
		// readiness barrier even when both subscribed to the same events.
		for _, topic := range append(slices.Clone(topics), "ready"+suffix) {
			msg, _ := json.Marshal(map[string]string{"type": "subscribe", "topic": topic})
			if err := bus.Write(ctx, websocket.MessageText, msg); err != nil {
				t.Fatal(err)
			}
		}
		for sc.Status().BusTopics != len(topics)+len(peers) {
			select {
			case <-ctx.Done():
				t.Fatal("bus subscriptions timed out")
			case <-time.After(5 * time.Millisecond):
			}
		}
	}
	return func(topic string, sequence uint64) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
		defer cancel()
		for i, bus := range peers {
			kind, b, err := bus.Read(ctx)
			if err != nil {
				t.Fatalf("bus %s: %v", topic, err)
			}
			var msg struct {
				Type, Topic, FromApp, FromID string
				Data                         map[string]json.RawMessage
			}
			if kind != websocket.MessageText || json.Unmarshal(b, &msg) != nil || msg.Type != "event" ||
				msg.Topic != topic || msg.FromApp != "local" || msg.FromID != "host" ||
				parse[uint64](t, msg.Data["sequence"]) != sequence {
				t.Fatalf("unexpected bus event on peer %d, got %q, expected %q #%d", i, msg.Topic, topic, sequence)
			}
			if i == 0 {
				if len(msg.Data) != 1 {
					t.Fatal("legacy event included more than the sequence")
				}
			} else {
				provider, _, _ := strings.Cut(topic, ".")
				if len(msg.Data) != 3 || parse[string](t, msg.Data["driver"]) != provider || parse[string](t, msg.Data["event"]) != topic {
					t.Fatal("structured event leaked payload or omitted its provider or event")
				}
			}
		}
		t.Logf("bus %s sequence %d, legacy and opt-in metadata verified", topic, sequence)
	}
}

func parse[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func checkProviders(t *testing.T, data []byte, ids []string) {
	t.Helper()
	list := parse[[]vdp.Welcome](t, data)
	if len(list) != len(ids) {
		t.Fatalf("expected %d providers, got %d", len(ids), len(list))
	}
	for i, w := range list {
		if w.Driver != ids[i] || w.Version != 1 || len(w.Capabilities) < 5 {
			t.Fatalf("bad VDP handshake for %s", ids[i])
		}
	}
}

func checkMCP(t *testing.T, run func(string, ...string) []byte, ids []string, nodes map[string]graph.NodeID) {
	t.Helper()
	var requests bytes.Buffer
	enc := json.NewEncoder(&requests)
	send := func(id int, method string, args any) {
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": args}); err != nil {
			t.Fatal(err)
		}
	}
	send(1, "initialize", map[string]string{"protocolVersion": "2025-06-18"})
	requests.WriteString("{\"jsonrpc\":\"2.0\",\"method\":\"notifications/initialized\"}\n")
	send(2, "tools/call", map[string]any{"name": "inspect_vdp", "arguments": map[string]string{}})
	for i, id := range ids {
		send(i+3, "tools/call", map[string]any{"name": "query_graph", "arguments": map[string]string{"kind": "vdp", "provider": id}})
	}
	d := json.NewDecoder(bytes.NewReader(run(requests.String(), "mcp")))
	for i := 1; i <= 2+len(ids); i++ {
		var resp struct {
			ID     int
			Error  json.RawMessage
			Result struct {
				ProtocolVersion   string
				IsError           bool
				StructuredContent struct{ Items json.RawMessage }
			}
		}
		if err := d.Decode(&resp); err != nil || resp.ID != i || len(resp.Error) != 0 || resp.Result.IsError {
			t.Fatalf("MCP response %d failed: %v", i, err)
		}
		data := resp.Result.StructuredContent.Items
		switch i {
		case 1:
			if resp.Result.ProtocolVersion != "2025-06-18" {
				t.Fatal("MCP negotiation failed")
			}
		case 2:
			checkProviders(t, data, ids)
		default:
			id := ids[i-3]
			result := parse[[]graph.Node](t, data)
			if !slices.ContainsFunc(result, func(n graph.Node) bool { return n.ID == nodes[id] && n.Provider == id && n.Kind == graph.VDP }) {
				t.Fatalf("MCP missing %s", nodes[id])
			}
			redacted := map[string][]string{
				"native": {"address"},
				"net":    {"trace", "rules", "server", "clients"},
				"vm":     {"evidence"},
			}
			for _, n := range result {
				if n.Provider != id || !strings.HasPrefix(string(n.ID), id+"/") {
					t.Fatalf("provider scope escaped for %s", id)
				}
				if n.ID == nodes[id] {
					for _, name := range redacted[id] {
						if !slices.ContainsFunc(n.Cells, func(cell graph.StateCell) bool {
							return cell.Name == name && string(cell.Value) == `"[redacted]"`
						}) {
							t.Fatalf("MCP did not redact %s.%s", n.ID, name)
						}
					}
				}
				if n.ID == "native/fixture" {
					for _, name := range []string{"scan", "scan.verify", "recipe.export"} {
						if !slices.ContainsFunc(n.Actions, func(a graph.ActionSpec) bool { return a.Name == name }) {
							t.Fatalf("MCP missing native action %s", name)
						}
					}
				}
			}
		}
	}
	if err := d.Decode(new(any)); !errors.Is(err, io.EOF) {
		t.Fatal("unexpected extra MCP output")
	}
	t.Log("MCP inspect_vdp and scoped query_graph for all four drivers")
}

func pin(t *testing.T, pid uint32) func() {
	t.Helper()
	if pid <= 1 {
		t.Fatal("missing owned PID")
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = syscall.CloseHandle(h) })
	if result, err := syscall.WaitForSingleObject(h, 0); err != nil || result != syscall.WAIT_TIMEOUT {
		t.Fatalf("PID %d not live", pid)
	}
	return func() {
		var code uint32
		if result, err := syscall.WaitForSingleObject(h, 2000); err != nil || result != syscall.WAIT_OBJECT_0 {
			t.Errorf("PID %d survived cleanup", pid)
		} else if err := syscall.GetExitCodeProcess(h, &code); err != nil || code != 0 {
			t.Errorf("PID %d exit %d: %v", pid, code, err)
		}
	}
}

func compileCLI(t *testing.T, profile string) string {
	t.Helper()
	cli := filepath.Join(profile, "voodoo.exe")
	compile := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", cli, "../cmd/voodoo")
	if b, err := compile.CombinedOutput(); err != nil {
		t.Fatalf("building CLI: %v\n%s", err, b)
	}
	return cli
}

func TestIsolatedHost(t *testing.T) {
	t.Setenv("GOPROXY", "off")
	profile := privateDir(t, ".")
	cli := compileCLI(t, profile)
	ids := []string{"gfx", "native", "net", "vm"}
	backends := map[string]string{"gfx": "dx11", "vm": "jvm"}
	nodes := map[string]graph.NodeID{"gfx": "gfx/pipeline", "native": "native/fixture", "net": "net/loopback", "vm": "vm/root"}
	drivers := map[string]string{}
	for _, id := range ids {
		drivers[id] = build(t, id, backends[id])
	}
	sc := isolatedHost(t, profile)
	info := sc.Info()
	h := hostCLI{cli, info}
	run := func(input string, args ...string) []byte {
		t.Helper()
		return h.command(t, input, true, args...)
	}
	call := func(op string, r session.Request) json.RawMessage {
		t.Helper()
		b, err := sidecar.Call(t.Context(), &info, op, r)
		if err != nil {
			t.Fatalf("%s %s %s: %v", op, r.Node, r.Name, err)
		}
		return b
	}
	read := func(node graph.NodeID, name string) graph.StateCell {
		t.Helper()
		cell := parse[graph.StateCell](t, call("graph.read", session.Request{Node: node, Name: name}))
		if cell.Name != name || len(cell.Value) == 0 {
			t.Fatalf("missing %s.%s", node, name)
		}
		return cell
	}
	expectBus := subscribe(t, sc)
	connect := func(id string) {
		t.Helper()
		args := []string{"vdp", "connect", "--command", drivers[id], "--json"}
		if b := backends[id]; b != "" {
			args = append(args, "--", "-backend", b)
		}
		w := parse[vdp.Welcome](t, run("", args...))
		if w.Driver != id || w.Version != 1 {
			t.Fatalf("CLI connect %s", id)
		}
	}
	for _, id := range ids {
		connect(id)
	}
	checkProviders(t, run("", "vdp", "list", "--json"), ids)
	var exited []func()
	track := func() {
		for _, claim := range driverClaims(t, 4) {
			exited = append(exited, pin(t, uint32(claim.PID)))
		}
		for _, id := range ids {
			list := parse[[]graph.Node](t, run("", "graph", "query", "--provider", id, "--kind", "vdp", "--json"))
			if !slices.ContainsFunc(list, func(n graph.Node) bool { return n.ID == nodes[id] && n.Provider == id }) {
				t.Fatalf("CLI missing %s", id)
			}
			if id == "net" {
				type process struct{ PID uint32 }
				server := parse[process](t, read(nodes[id], "server").Value)
				clients := parse[[]process](t, read(nodes[id], "clients").Value)
				if len(clients) != 4 {
					t.Fatal("missing TLS clients")
				}
				for _, p := range append(clients, server) {
					exited = append(exited, pin(t, p.PID))
				}
			} else {
				exited = append(exited, pin(t, parse[uint32](t, read(nodes[id], "pid").Value)))
			}
		}
	}
	track()
	checkMCP(t, run, ids, nodes)
	// This manually connected test copy is not in the trusted installation.
	// The handshake name alone must not grant the scanner capability.
	h.tool(t, "verify_score", map[string]any{}, false)
	for _, edit := range []struct {
		node                graph.NodeID
		name, before, after string
	}{
		{"native/fixture", "patch", "0", "1"},
		{"vm/player", "score", "100", "325"},
		{"gfx/pipeline", "wireframe", "false", "true"},
		{"net/loopback", "tracing", "true", "false"},
	} {
		old := read(edit.node, edit.name)
		if !old.Writable || string(old.Value) != edit.before || old.Revision != 0 {
			t.Fatalf("bad baseline %s.%s", edit.node, edit.name)
		}
		result := parse[graph.Effect](t, run("", "graph", "write", string(edit.node), edit.name, "--expected", "0", "--value", edit.after, "--json"))
		if result.UndoID != "" || string(result.Value) != edit.after {
			t.Fatalf("unexpected CLI write effect %s", edit.node)
		}
		switch edit.node {
		case "vm/player":
			expectBus("vm.mutate", 1)
			expectBus("vm.watch", 2)
		case "gfx/pipeline":
			expectBus("gfx.swap", 3)
		}
		req := session.Request{Node: edit.node, Name: edit.name, Expected: &old.Revision, Value: old.Value}
		if _, err := sidecar.Call(t.Context(), &info, "graph.write", req); err == nil {
			t.Fatalf("stale CAS accepted for %s", edit.node)
		}
		newCell := parse[graph.StateCell](t, run("", "graph", "read", string(edit.node), edit.name, "--json"))
		if newCell.Revision != 1 || string(newCell.Value) != edit.after {
			t.Fatalf("write mismatch for %s", edit.node)
		}
	}
	invoke := func(node graph.NodeID, name, arg string) json.RawMessage {
		t.Helper()
		result := parse[graph.Effect](t, run("", "graph", "invoke", string(node), name, "--value", arg, "--json"))
		if result.UndoID != "" || len(result.Value) == 0 {
			t.Fatalf("missing result or exposed receipt for %s", name)
		}
		return result.Value
	}
	fault := parse[struct{ Recovered, BytesRestored bool }](t, invoke(nodes["native"], "fault", "{\"kind\":\"illegal\"}"))
	if !fault.Recovered || !fault.BytesRestored || string(read(nodes["native"], "value").Value) != "42" {
		t.Fatal("failed live recovery")
	}
	expectBus("native.rollback", 4)
	// Leave a scaled clock and paused sampler on the undo stack alongside
	// the live code edit. This is the same session that the CLI will close.
	run("", "graph", "write", "native/fixture", "scale", "--expected", "0", "--value", "4", "--json")
	run("", "graph", "write", "native/fixture", "paused", "--expected", "0", "--value", "true", "--json")
	startTime := parse[struct{ VirtualMs float64 }](t, read(nodes["native"], "time").Value)
	invoke(nodes["native"], "step", `{"ms":37}`)
	stopTime := parse[struct {
		VirtualMs, Scale float64
		Paused           bool
	}](t, read(nodes["native"], "time").Value)
	if !stopTime.Paused || stopTime.Scale != 4 || stopTime.VirtualMs-startTime.VirtualMs < 36.999 || stopTime.VirtualMs-startTime.VirtualMs > 37.001 {
		t.Fatal("CLI did not advance the paused 4x clock by 37 ms")
	}
	invoke(nodes["vm"], "gc", "{}")
	if string(read("vm/player", "score").Value) != "325" {
		t.Fatal("lost VM edit after GC")
	}
	call("graph.write", session.Request{Node: nodes["net"], Name: "tracing", Value: json.RawMessage("true")})
	invoke(nodes["net"], "rule.add", "{\"field\":\"message\",\"from\":\"hello\",\"to\":\"world\",\"scope\":\"both\"}")
	batchArgs, _ := json.Marshal(map[string]string{"body": "{\"message\":\"hello\"}"})
	batch := parse[[]struct {
		Changed        bool
		Sent, Received string
	}](t, invoke(nodes["net"], "batch", string(batchArgs)))
	if len(batch) != 4 {
		t.Fatal("incomplete loopback batch")
	}
	for i, r := range batch {
		if !r.Changed || r.Sent != "{\"message\":\"world\"}" || r.Sent != r.Received {
			t.Fatal("transform mismatch")
		}
		expectBus("net.trace", uint64(5+i))
	}
	// Save the actual CLI responses before releasing every session. No
	// executable or argument is taken from the serialized manifest.
	exportArgs := map[string]string{
		"gfx":    `{"source":"float4 main() : SV_Target { return float4(0,1,0,1); }"}`,
		"native": `{"score":301}`,
		"net":    `{}`,
		"vm":     `{"path":"/root/player/score","value":302}`,
	}
	for _, id := range ids {
		doc := parse[string](t, invoke(nodes[id], "recipe.export", exportArgs[id]))
		m, err := modpkg.ParseManifest([]byte(doc))
		if err != nil || m.Mod.Schema != 3 || len(m.Drivers) != 1 || m.Drivers[0].Name != id {
			t.Fatalf("invalid CLI manifest for %s: %v", id, err)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(drivers[id]), "mod.toml"), []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run("", "vdp", "disconnect", "gfx", "--json")
	checkProviders(t, call("vdp.list", session.Request{}), ids[1:])
	driverClaims(t, 3)
	run("", "undo", "local", "--json")
	checkProviders(t, call("vdp.list", session.Request{}), nil)
	driverClaims(t, 0)
	for _, check := range exited {
		check()
	}
	if len(exited) != 12 {
		t.Fatalf("tracked %d processes, expected 12", len(exited))
	}
	t.Log("CLI disconnect and undo local closed all four providers and eight fixture processes, WAL claims 4 -> 3 -> 0")

	// Keep the lower-level graph replay path covered independently of the
	// CLI manifest installation and opaque rollback tests.
	exited = nil
	for _, id := range ids {
		connect(id)
	}
	track()
	if string(read(nodes["native"], "score").Value) != "100" || string(read("vm/player", "score").Value) != "100" ||
		string(read(nodes["net"], "rules").Value) != "[]" || string(read(nodes["gfx"], "pixel").Value) != "[255,0,0,255]" {
		t.Fatal("unexpected state in replacement sessions")
	}
	for _, id := range ids {
		doc, err := os.ReadFile(filepath.Join(filepath.Dir(drivers[id]), "mod.toml"))
		if err != nil {
			t.Fatal(err)
		}
		args, _ := json.Marshal(map[string]string{"toml": string(doc)})
		invoke(nodes[id], "recipe.apply", string(args))
		switch id {
		case "gfx":
			expectBus("gfx.swap", 1)
		case "vm":
			expectBus("vm.mutate", 2)
			expectBus("vm.watch", 3)
		}
	}
	if string(read(nodes["native"], "score").Value) != "301" || string(read("vm/player", "score").Value) != "302" ||
		string(read(nodes["gfx"], "pixel").Value) != "[0,255,0,255]" {
		t.Fatal("CLI recipe replay did not reach intended state")
	}
	reply := parse[struct {
		Changed  bool
		Received string
	}](t, invoke(nodes["net"], "exchange",
		`{"backend":"schannel","protocol":"ws","body":"{\"message\":\"hello\"}"}`))
	if !reply.Changed || reply.Received != `{"message":"world"}` {
		t.Fatal("missing replayed rule on new TLS connection")
	}
	// 'undo local' destroys the old workspace. The bus socket survives, but
	// the sequence belongs to the newly created workspace.
	expectBus("net.trace", 4)
	run("", "undo", "local", "--json")
	checkProviders(t, call("vdp.list", session.Request{}), nil)
	driverClaims(t, 0)
	for _, check := range exited {
		check()
	}
	t.Log("All four saved mod.toml documents replayed by graph invoke on fresh children, then undo local")
}
