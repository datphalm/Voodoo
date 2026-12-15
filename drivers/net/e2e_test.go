//go:build windows && amd64

package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/drivers/internal/driverkit/verify"
	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	rt "voodoo/internal/runtime"
	"voodoo/internal/vdp"
)

func buildNetE2E(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs("testdata/fixture")
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp(root, "e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	cmd := exec.CommandContext(t.Context(), "powershell.exe", "-NoProfile", "-NonInteractive", "-File", "./build.ps1", "-TestRun", filepath.Base(dir))
	log, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("building loopback fixtures: %v\n%s", err, log)
	}
	t.Logf("loopback imports\n%s", log)
	return filepath.Join(dir, "voodoo-driver-net.exe")
}

type serverReport struct {
	PID                                 uint32
	Thumbprint                          string
	Port, Connections, Active, HTTP, WS int
}
type netPeer struct {
	PID                           uint32
	Backend, Protocol, Thumbprint string
	Reads, Writes, Handles        int
}
type netTrace struct {
	netPeer
	Sent, Received, Original    string
	Changed                     bool
	RequestBytes, ResponseBytes int
}
type netE2E struct {
	t       *testing.T
	host    *vdp.Client
	server  serverReport
	peers   map[string]netPeer
	handles map[uint32]syscall.Handle
	closed  bool
}

func loopJSON[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v *T
	if err := json.Unmarshal(raw, &v); err != nil || v == nil {
		t.Fatalf("invalid JSON value %.512s: %v", raw, err)
	}
	return *v
}

func (s *netE2E) read(name string) json.RawMessage {
	s.t.Helper()
	c, err := s.host.Read(s.t.Context(), graph.CellRef{Node: "loopback", Name: name})
	if err != nil || c.Name != name || c.Writable != (name == "tracing" || name == "rules") {
		s.t.Fatalf("read %s: %v %+v", name, err, c)
	}
	return c.Value
}

func (s *netE2E) invoke(name string, args any) (graph.Effect, error) {
	b, err := json.Marshal(args)
	if err != nil {
		return graph.Effect{}, err
	}
	return s.host.Invoke(s.t.Context(), graph.Action{Node: "loopback", Name: name, Args: b})
}

func (s *netE2E) action(name string, args any) graph.Effect {
	s.t.Helper()
	e, err := s.invoke(name, args)
	if err != nil {
		s.t.Fatalf("%s: %v", name, err)
	}
	reversible := name == "rule.add" || name == "rule.remove" || name == "recipe.apply"
	if (e.UndoID != "") != reversible {
		s.t.Fatalf("%s receipt %q", name, e.UndoID)
	}
	return e
}

func (s *netE2E) undo(receipt string) {
	s.t.Helper()
	if err := s.host.Rollback(s.t.Context(), receipt); err != nil {
		s.t.Fatalf("rollback %s: %v", receipt, err)
	}
}

func (s *netE2E) track(exe, backend string, pid uint32) {
	s.t.Helper()
	if pid == 0 || s.handles[pid] != 0 {
		s.t.Fatalf("duplicate or missing %s process %d", backend, pid)
	}
	h, err := syscall.OpenProcess(syscall.SYNCHRONIZE|syscall.PROCESS_QUERY_INFORMATION, false, pid)
	if err != nil {
		s.t.Fatal(err)
	}
	s.handles[pid] = h
	path := make([]uint16, 32768)
	n := uint32(len(path))
	query := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW")
	if ok, _, err := query.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&n))); ok == 0 {
		s.t.Fatal(err)
	}
	expected := filepath.Join(filepath.Dir(exe), "testdata", "fixture", backend+"-fixture.exe")
	if actual := syscall.UTF16ToString(path[:n]); !strings.EqualFold(actual, expected) {
		s.t.Fatalf("unexpected process %d: %s", pid, actual)
	}
}

func (s *netE2E) close() {
	if s.closed {
		return
	}
	s.closed = true
	if err := s.host.Close(); err != nil {
		s.t.Error(err)
	}
	for pid, h := range s.handles {
		var code uint32
		if wait, err := syscall.WaitForSingleObject(h, 2000); err != nil || wait != syscall.WAIT_OBJECT_0 {
			s.t.Errorf("fixture %d alive after shutdown: wait=%d, %v", pid, wait, err)
		} else if err := syscall.GetExitCodeProcess(h, &code); err != nil || code != 0 {
			s.t.Errorf("fixture %d exit code %#x: %v", pid, code, err)
		}
	}
	if s.server.Port != 0 {
		addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(s.server.Port))
		ctx, cancel := context.WithTimeout(s.t.Context(), 300*time.Millisecond)
		defer cancel()
		if c, err := (&net.Dialer{}).DialContext(ctx, "tcp4", addr); err == nil {
			c.Close()
			s.t.Errorf("server still accepting on %s", addr)
		}
	}
}

func startNetE2E(t *testing.T, exe string) *netE2E {
	t.Helper()
	c, err := vdp.Start(t.Context(), exe)
	if err != nil {
		t.Fatal(err)
	}
	return trackNetE2E(t, exe, c)
}

func trackNetE2E(t *testing.T, exe string, c *vdp.Client) *netE2E {
	t.Helper()
	s := &netE2E{t: t, host: c, peers: map[string]netPeer{}, handles: map[uint32]syscall.Handle{}}
	t.Cleanup(func() {
		s.close()
		for _, h := range s.handles {
			if err := syscall.CloseHandle(h); err != nil {
				t.Error(err)
			}
		}
	})
	s.server = loopJSON[serverReport](t, s.read("server"))
	server := s.server
	if pin, err := hex.DecodeString(server.Thumbprint); err != nil || len(pin) != 32 || server.Port < 1 || server.Port > 65535 ||
		server.Active != 4 || server.Connections != 4 || server.HTTP != 0 || server.WS != 0 {
		t.Fatalf("invalid initial server %+v", server)
	}
	s.track(exe, "server", server.PID)
	for _, p := range loopJSON[[]netPeer](t, s.read("clients")) {
		if p.Thumbprint != server.Thumbprint || p.Handles < 1 || p.Backend != "schannel" && p.Backend != "openssl" || p.Protocol != "http" && p.Protocol != "ws" {
			t.Fatalf("unexpected peer %+v", p)
		}
		s.track(exe, p.Backend, p.PID)
		key := p.Backend + "/" + p.Protocol
		if _, exists := s.peers[key]; exists {
			t.Fatalf("duplicate transport %s", key)
		}
		s.peers[key] = p
	}
	if len(s.peers) != 4 || !loopJSON[bool](t, s.read("tracing")) || len(loopJSON[[]Rule](t, s.read("rules"))) != 0 {
		t.Fatal("expected all four transports, default tracing and no rules")
	}
	t.Logf("live loopback PID %d port %d, pin %s, clients %+v", server.PID, server.Port, server.Thumbprint, s.peers)
	return s
}

func (s *netE2E) checkTrace(x netTrace, body, want string) {
	s.t.Helper()
	p := s.peers[x.Backend+"/"+x.Protocol]
	if p.PID == 0 || p.PID != x.PID || x.Thumbprint != s.server.Thumbprint || x.Reads <= p.Reads || x.Writes <= p.Writes ||
		x.Original != body || x.Sent != want || x.Received != want || x.Changed != (body != want) ||
		x.RequestBytes <= len(want) || x.ResponseBytes <= len(want) {
		s.t.Fatalf("unexpected TLS observation %+v for %.140s", x, body)
	}
	if x.Protocol == "ws" {
		overhead := 2
		if len(want) > 125 {
			overhead = 4
		}
		if x.ResponseBytes != overhead+len(want) || x.RequestBytes != overhead+4+len(want) {
			s.t.Fatalf("incorrect WS lengths %+v", x)
		}
	}
}

func (s *netE2E) checkBatch(result graph.Effect, body, want string) {
	s.t.Helper()
	rows := loopJSON[[]netTrace](s.t, result.Value)
	seen := map[string]bool{}
	for _, row := range rows {
		s.checkTrace(row, body, want)
		seen[row.Backend+"/"+row.Protocol] = true
	}
	if len(rows) != 4 || len(seen) != 4 {
		s.t.Fatalf("expected four distinct connections %+v", seen)
	}
}

func (s *netE2E) batch(body, want string) {
	s.t.Helper()
	s.checkBatch(s.action("batch", map[string]string{"body": body}), body, want)
}

func (s *netE2E) checkPins() {
	t := s.t
	t.Helper()
	for i, backend := range []string{"schannel", "openssl"} {
		bad := loopJSON[struct {
			Rejected                  bool
			Backend, Reason, Observed string
			PID                       uint32
			Writes                    *int
		}](t, s.action("pin.reject", map[string]string{"backend": backend}).Value)
		if !bad.Rejected || bad.Backend != backend || bad.Reason != "pin mismatch" || bad.Observed != s.server.Thumbprint ||
			bad.PID == 0 || s.handles[bad.PID] != 0 || bad.Writes == nil || *bad.Writes != 0 {
			t.Fatalf("incorrect pin rejection %+v", bad)
		}
		report := loopJSON[serverReport](t, s.read("server"))
		if report.HTTP != 0 || report.WS != 0 || report.Connections != s.server.Connections+i+1 || report.Thumbprint != s.server.Thumbprint {
			t.Fatalf("mismatch client sent data or did not handshake %+v", report)
		}
		t.Logf("%s mismatch PID %d rejected before application writes", backend, bad.PID)
	}
}

func (s *netE2E) testTrace(body, want string) {
	t := s.t
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ch, err := s.host.Subscribe(ctx, graph.Subscription{Topics: []string{"net.trace"}})
	if err != nil {
		t.Fatal(err)
	}
	// Exercise the same topic-prefix and node filtering as the real registry.
	filtered, err := s.host.Subscribe(ctx, graph.Subscription{
		Topics: []string{"net.*"}, Selector: graph.Selector{Provider: "net", Kind: graph.VDP, CSS: "stream"},
		Cells: []graph.CellRef{{Node: "loopback", Name: "trace"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	var unrelated []<-chan graph.Event
	for _, sub := range []graph.Subscription{
		{Selector: graph.Selector{CSS: "pipeline"}},
		{Selector: graph.Selector{Provider: "native"}},
		{Cells: []graph.CellRef{{Node: "loopback", Name: "server"}}},
		{Topics: []string{"native.*"}},
	} {
		other, err := s.host.Subscribe(ctx, sub)
		if err != nil {
			t.Fatal(err)
		}
		unrelated = append(unrelated, other)
	}
	args := map[string]string{"body": body, "backend": "schannel", "protocol": "http"}
	r := loopJSON[netTrace](t, s.action("exchange", args).Value)
	s.checkTrace(r, body, want)
	var sequence uint64
	for _, events := range []<-chan graph.Event{ch, filtered} {
		select {
		case e, ok := <-events:
			if !ok || e.Topic != "net.trace" || e.Cell != "trace" || e.Node != "loopback" || e.Sequence == 0 || sequence != 0 && sequence != e.Sequence || loopJSON[netTrace](t, e.Data) != r {
				t.Fatalf("unexpected trace event %+v", e)
			}
			sequence = e.Sequence
		case <-time.After(2 * time.Second):
			t.Fatal("missing subscribed TLS event")
		}
	}
	for _, events := range unrelated {
		select {
		case e := <-events:
			t.Fatalf("trace delivered to unrelated subscriber %s", e.Topic)
		default:
		}
	}
	change, err := s.host.Write(ctx, graph.Write{Cell: graph.CellRef{Node: "loopback", Name: "tracing"}, Value: json.RawMessage("false")})
	if err != nil || change.UndoID == "" || loopJSON[bool](t, s.read("tracing")) {
		t.Fatalf("disable tracing %+v: %v", change, err)
	}
	history := loopJSON[[]netTrace](t, s.read("trace"))
	s.batch(body, want)
	if len(history) != 4 || !slices.Equal(history, loopJSON[[]netTrace](t, s.read("trace"))) {
		t.Fatal("recorded history changed while tracing was disabled")
	}
	// VDP dispatch emits notifications before replying. No sleeps or timing
	// windows are needed to prove that tracing=false suppressed this batch.
	select {
	case e := <-ch:
		t.Fatalf("received trace while disabled: %+v", e)
	default:
	}
	s.undo(change.UndoID)
	if !loopJSON[bool](t, s.read("tracing")) {
		t.Fatal("trace toggle was not restored")
	}
}

func (s *netE2E) journalLimit(body string) {
	t := s.t
	t.Helper()
	initial := loopJSON[serverReport](t, s.read("server"))
	cell := graph.CellRef{Node: "loopback", Name: "tracing"}
	before, err := s.host.Read(t.Context(), cell)
	if err != nil || string(before.Value) != "true" {
		t.Fatalf("initial tracing state: %v", err)
	}
	const capacity = 4096
	seen := make(map[string]bool, capacity)
	var receipts []string
	write := func(enabled bool) (graph.Effect, error) {
		return s.host.Write(t.Context(), graph.Write{Cell: cell, Value: json.RawMessage(strconv.FormatBool(enabled))})
	}
	for i := range capacity {
		e, err := write(i%2 != 0)
		if err != nil || e.UndoID == "" || seen[e.UndoID] || string(e.Value) != strconv.FormatBool(i%2 != 0) {
			t.Fatalf("receipt %d: %+v %v", i, e, err)
		}
		seen[e.UndoID] = true
		receipts = append(receipts, e.UndoID)
	}
	var rpc *vdp.RPCError
	if _, err := write(false); !errors.As(err, &rpc) || rpc.Code != -32000 || !strings.Contains(rpc.Message, "journal full") {
		t.Fatalf("expected journal capacity error, got %v", err)
	}
	full, err := s.host.Read(t.Context(), cell)
	if err != nil || full.Revision != before.Revision+capacity || string(full.Value) != "true" {
		t.Fatalf("overflow changed state: %+v %v", full, err)
	}
	// The rejected edit must have left real observation enabled.
	s.batch(body, body)
	if rows := loopJSON[[]netTrace](t, s.read("trace")); len(rows) != 4 || rows[0].Received != body {
		t.Fatal("no live trace at capacity")
	}
	for _, receipt := range slices.Backward(receipts) {
		s.undo(receipt)
	}
	restored, err := s.host.Read(t.Context(), cell)
	if err != nil || restored.Revision != before.Revision+2*capacity || string(restored.Value) != "true" {
		t.Fatalf("restored tracing: %+v %v", restored, err)
	}
	last, err := write(false)
	if err != nil || last.UndoID == "" || seen[last.UndoID] {
		t.Fatalf("journal did not recover: %v", err)
	}
	s.undo(last.UndoID)
	end := loopJSON[serverReport](t, s.read("server"))
	if end.PID != initial.PID || end.Active != 4 || end.Connections != initial.Connections || end.HTTP != initial.HTTP+2 || end.WS != initial.WS+2 {
		t.Fatal("unexpected connection changes during journal stress")
	}
	t.Logf("%d unique receipts restored, overflow rejected before mutation, four live connections retained", capacity)
}

// PROCESS_MEMORY_COUNTERS_EX on Win64. Sample private commit, not address
// space reservations or the OS working set. A bounded trend is an empirical
// regression check, not a claim about every possible workload.
func privateCommit(t *testing.T, h syscall.Handle) uintptr {
	t.Helper()
	var counters struct {
		Size, Faults uint32
		Counters     [9]uintptr
	}
	counters.Size = uint32(unsafe.Sizeof(counters))
	query := syscall.NewLazyDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")
	if ok, _, err := query.Call(uintptr(h), uintptr(unsafe.Pointer(&counters)), uintptr(counters.Size)); ok == 0 {
		t.Fatal(err)
	}
	return counters.Counters[8]
}

func (s *netE2E) stress(body, want string) {
	t := s.t
	t.Helper()
	for range 8 {
		s.batch(body, want)
	}
	base := loopJSON[serverReport](t, s.read("server"))
	if base.Active != 4 || base.Connections != 6 {
		t.Fatalf("unexpected live sessions %+v", base)
	}
	warm := map[uint32]netPeer{}
	memory := map[uint32]uintptr{}
	for _, p := range loopJSON[[]netPeer](t, s.read("clients")) {
		warm[p.PID] = p
		memory[p.PID] = privateCommit(t, s.handles[p.PID])
	}
	// Four outstanding host requests, each committing on four live sockets.
	// Distinct sequence numbers catch dropped and misrouted replies.
	const rounds = 16
	const parallel = 4
	for i := range rounds {
		var wg sync.WaitGroup
		var results [parallel]graph.Effect
		var failures [parallel]error
		var inputs, outputs [parallel]string
		for j := range parallel {
			seq := strconv.Itoa(i*parallel + j)
			inputs[j] = strings.Replace(body, "9007199254740993", seq, 1)
			outputs[j] = strings.Replace(want, "9007199254740993", seq, 1)
			wg.Go(func() { results[j], failures[j] = s.invoke("batch", map[string]string{"body": inputs[j]}) })
		}
		wg.Wait()
		for j := range results {
			if failures[j] != nil {
				t.Fatal(failures[j])
			}
			s.checkBatch(results[j], inputs[j], outputs[j])
		}
	}
	after := loopJSON[serverReport](t, s.read("server"))
	const count = rounds * parallel
	if after.PID != base.PID || after.Port != base.Port || after.Connections != base.Connections || after.Active != 4 ||
		after.HTTP-base.HTTP != 2*count || after.WS-base.WS != 2*count {
		t.Fatalf("unexpected traffic counts %+v -> %+v", base, after)
	}
	clients := loopJSON[[]netPeer](t, s.read("clients"))
	if len(clients) != 4 {
		t.Fatalf("expected four clients after traffic %+v", clients)
	}
	for _, p := range clients {
		x, ok := warm[p.PID]
		mem := privateCommit(t, s.handles[p.PID])
		if !ok || p.Thumbprint != x.Thumbprint || p.Backend != x.Backend || p.Protocol != x.Protocol || p.Reads < x.Reads+count || p.Writes < x.Writes+count ||
			p.Handles > x.Handles+2 || mem > memory[p.PID]+4<<20 {
			t.Fatalf("transport or resource drift %+v -> %+v (private bytes %d -> %d)", x, p, memory[p.PID], mem)
		}
		t.Logf("%s/%s PID %d, %d replies, handles %d -> %d, private bytes %d -> %d", p.Backend, p.Protocol, p.PID, count, x.Handles, p.Handles, memory[p.PID], mem)
	}
}

// Race a rollback against multiple outstanding batches. An entire batch
// must use one rule snapshot. Every batch issued afterwards must pass through.
func (s *netE2E) undoDuringTraffic(receipt, body, want string) {
	const parallel = 8
	t := s.t
	t.Helper()
	before := loopJSON[serverReport](t, s.read("server"))
	start := make(chan struct{})
	var wg sync.WaitGroup
	var results [parallel]graph.Effect
	var failures [parallel]error
	var rollback error
	for i := range parallel {
		wg.Go(func() {
			<-start
			results[i], failures[i] = s.invoke("batch", map[string]string{"body": body})
		})
	}
	wg.Go(func() {
		<-start
		rollback = s.host.Rollback(t.Context(), receipt)
	})
	close(start)
	wg.Wait()
	if rollback != nil {
		t.Fatal(rollback)
	}
	for i, e := range results {
		if failures[i] != nil {
			t.Fatal(failures[i])
		}
		rows := loopJSON[[]netTrace](t, e.Value)
		if len(rows) != 4 {
			t.Fatal("partial response during undo")
		}
		expected := body
		if rows[0].Changed {
			expected = want
		}
		s.checkBatch(e, body, expected)
	}
	s.batch(body, body)
	after := loopJSON[serverReport](t, s.read("server"))
	if after.Connections != before.Connections || after.Active != 4 || after.HTTP-before.HTTP != 2*(parallel+1) || after.WS-before.WS != 2*(parallel+1) {
		t.Fatalf("connection or traffic loss during rollback %+v -> %+v", before, after)
	}
}

func (s *netE2E) exercise(body, want string, rule Rule) string {
	t := s.t
	t.Helper()
	s.checkPins()
	s.batch(body, body)
	add := s.action("rule.add", rule)
	if rules := loopJSON[[]Rule](t, s.read("rules")); !slices.Equal(rules, []Rule{rule}) {
		t.Fatalf("bad rule %+v", rules)
	}
	s.testTrace(body, want)
	s.stress(body, want)
	// A failed transform must leave all four streams ready for the next
	// request, including the ones already staged in this batch.
	tooLong := body + strings.Repeat(" ", 8192-len(body))
	before := loopJSON[serverReport](t, s.read("server"))
	for _, invalid := range []string{tooLong, "[]", "{\"x\":1,\"x\":2}"} {
		if _, err := s.invoke("batch", map[string]string{"body": invalid}); err == nil {
			t.Fatal("accepted invalid batch")
		}
	}
	if after := loopJSON[serverReport](t, s.read("server")); after != before {
		t.Fatalf("rejected batch changed server %+v -> %+v", before, after)
	}
	s.batch(body, want)
	doc := loopJSON[string](t, s.action("recipe.export", struct{}{}).Value)
	if again := loopJSON[string](t, s.action("recipe.export", struct{}{}).Value); again != doc || strings.Contains(doc, s.server.Thumbprint) {
		t.Fatal("nondeterministic or endpoint-bound recipe")
	}
	remove := s.action("rule.remove", map[string]int{"index": 0})
	if err := s.host.Rollback(t.Context(), add.UndoID); err == nil {
		t.Fatal("accepted out-of-order undo")
	}
	s.batch(body, body)
	s.undo(remove.UndoID)
	s.batch(body, want)
	s.undoDuringTraffic(add.UndoID, body, want)
	if err := s.host.Rollback(t.Context(), add.UndoID); err == nil {
		t.Fatal("accepted replay")
	}
	s.batch(tooLong, tooLong)
	// Fail the second transport after the first has been prepared. Reject
	// the entire batch, undo the rule, then reuse both staged connections.
	rule.Scope = "ws"
	onlyWS := s.action("rule.add", rule)
	before = loopJSON[serverReport](t, s.read("server"))
	if _, err := s.invoke("batch", map[string]string{"body": tooLong}); err == nil {
		t.Fatal("accepted oversized WS transform")
	}
	if after := loopJSON[serverReport](t, s.read("server")); after != before {
		t.Fatalf("partial send on invalid batch %+v -> %+v", before, after)
	}
	partial := loopJSON[[]netTrace](t, s.action("batch", map[string]string{"body": body}).Value)
	if len(partial) != 4 {
		t.Fatal("partial response after aborted batch")
	}
	for _, x := range partial {
		observed := body
		if x.Protocol == "ws" {
			observed = want
		}
		s.checkTrace(x, body, observed)
	}
	s.undo(onlyWS.UndoID)
	s.batch(body, body)
	if end := loopJSON[serverReport](t, s.read("server")); end.Active != 4 || end.Connections != 6 || end.PID != s.server.PID {
		t.Fatalf("connection churn across rule undo %+v", end)
	}
	return doc
}

func TestNetE2E(t *testing.T) {
	exe := buildNetE2E(t)
	t.Run("mixedRuleUndo", func(t *testing.T) { testMixedRuleUndo(t, exe) })
	s := startNetE2E(t, exe)
	replacement := strings.Repeat("đổi màu ", 20)
	rule := Rule{Field: "message", From: "hello", To: replacement, Scope: "both"}
	body := " { \"message\" : \"hello\", \"id\":9007199254740993, \"nested\":{\"message\":\"hello\"} }\n"
	want := strings.Replace(body, "hello", replacement, 1)
	doc := s.exercise(body, want, rule)
	s.journalLimit(`{"message":"at capacity"}`)
	file := filepath.Join(filepath.Dir(exe), "mod.toml")
	if err := os.WriteFile(file, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	s.close()
	next := startNetE2E(t, exe)
	if next.server.Thumbprint == s.server.Thumbprint || next.server.PID == s.server.PID {
		t.Fatal("fresh session reused key or server process")
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	m, err := modpkg.ParseManifest(raw)
	if err != nil || m.Mod.Schema != 3 || m.Mod.Entry != "" || len(m.Drivers) != 1 || len(m.Rules) != 1 || m.Rules[0].Action != "vdp.invoke" {
		t.Fatalf("bad schema-3 recipe: %v\n%s", err, raw)
	}
	bad := strings.Replace(string(raw), filepath.Base(exe), "changed.exe", 1)
	if _, err := next.invoke("recipe.apply", map[string]string{"toml": bad}); err == nil {
		t.Fatal("accepted tampered document")
	}
	next.batch(body, body)
	effect := next.action("recipe.apply", map[string]string{"toml": string(raw)})
	next.batch(body, want)
	next.undo(effect.UndoID)
	next.batch(body, body)
	stack := rt.New(context.Background(), rt.Host{Driver: func(_ context.Context, spec rt.DriverSpec) (graph.GraphProvider, error) {
		if spec.Name != "net" || spec.Transport != "stdio" || spec.Command != filepath.Base(exe) || len(spec.Args) != 0 {
			return nil, errors.New("unexpected loopback driver")
		}
		return next.host, nil
	}})
	t.Cleanup(func() {
		if err := stack.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := stack.Install(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	next.batch(body, want)
	if err := stack.UndoMod(m.Mod.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-next.host.Done():
	default:
		t.Fatal("provider remained open after runtime undo")
	}
	next.close()
	t.Logf("saved recipe from server %d replayed against server %d with fresh certificate", s.server.PID, next.server.PID)
	verify.Contract(t, exe, nil, "net", "loopback", "tracing", false)
}
