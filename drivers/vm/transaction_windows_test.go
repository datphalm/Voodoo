//go:build windows && amd64

package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

func vmWrites(level, score int) object {
	return object{"writes": []object{
		{"path": "/root/level", "value": level},
		{"path": scorePath, "value": score},
	}}
}

// Exercise the private target parser independently of the bridge's input checks.
func checkTargetBatch(t *testing.T, exe, backend string) {
	t.Helper()
	d := vmDriver{backend: backend}
	if err := d.launchFixture(filepath.Join(filepath.Dir(exe), "testdata", "fixture")); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, line := range []string{
		"batch root level 99 player score 2147483648",
		"batch root level 99 root level 100",
		"batch player score -1 root pid 2",
		"batch player score -1 root level",
	} {
		if _, err := d.inspect(line); err == nil {
			t.Fatalf("fixture accepted %q", line)
		}
		state, err := d.inspect("status")
		if err != nil || state.paths["/root/level"].value != float64(7) || state.paths[scorePath].value != float64(100) {
			t.Fatalf("rejected target command changed state or lost the child: %v", err)
		}
	}
}

func testVMTransactions(t *testing.T, exe, backend string) {
	checkTargetBatch(t, exe, backend)
	s := startVMTest(t, exe, backend)
	if !slices.ContainsFunc(s.tree()["root"].Actions, func(a graph.ActionSpec) bool {
		return a.Name == "batch" && a.Reversible
	}) {
		t.Fatal("batch must advertise a reversible action")
	}
	checkWatch(t, s)
	checkCoherentQueries(t, s)
	s.alive()
	// Force close with a pending transaction. Clean teardown checks both
	// the driver's receipt restoration and the native ABI baseline.
	if e := s.action("batch", vmWrites(11, 22)); e.UndoID == "" {
		t.Fatal("missing batch receipt")
	}
	s.close()
	if backend == "python" {
		t.Run("setterFailure", func(t *testing.T) { checkSetterFailure(t, exe) })
	}
}

func checkWatch(t *testing.T, s *vmTest) {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	level := graph.CellRef{Node: "root", Name: "level"}
	score := graph.CellRef{Node: "player", Name: "score"}
	subscribe := func(topic, provider string, cells ...graph.CellRef) <-chan graph.Event {
		t.Helper()
		ch, err := s.driver.Subscribe(ctx, graph.Subscription{
			Topics: []string{topic}, Cells: cells, Selector: graph.Selector{Provider: provider, Kind: graph.VDP},
		})
		if err != nil {
			t.Fatal(err)
		}
		return ch
	}
	all := subscribe("vm.watch", "vm")
	scores := subscribe("vm.watch", "vm", score)
	mutated := subscribe("vm.mutate", "vm", score)
	other := subscribe("vm.watch", "gfx")

	// VDP writes notifications on the same pipe before the RPC response.
	// After the response, the client has already enqueued all matching events.
	next := func(ch <-chan graph.Event, cell graph.CellRef, topic string) graph.Event {
		t.Helper()
		select {
		case e, ok := <-ch:
			if !ok || e.Node != cell.Node || e.Cell != cell.Name || e.Topic != topic {
				t.Fatalf("wrong subscription event for %v %s: %+v", cell, topic, e)
			}
			return e
		default:
			t.Fatalf("missing %s for %v", topic, cell)
			return graph.Event{}
		}
	}
	quiet := func() {
		t.Helper()
		for _, ch := range []<-chan graph.Event{all, scores, mutated, other} {
			select {
			case e := <-ch:
				t.Fatalf("unexpected event or closed subscription: %+v", e)
			default:
			}
		}
	}
	var sequence uint64
	watch := func(cell graph.CellRef, restoring bool) {
		t.Helper()
		e := next(all, cell, "vm.watch")
		data := decodeVM[object](t, e.Data)
		revision := s.read(string(cell.Node), cell.Name).Revision
		if e.Sequence <= sequence || revision == 0 || len(data) != 3 || data["revision"] != float64(revision) ||
			data["changed"] != true || data["undo"] != restoring {
			t.Fatalf("bad or unredacted watch notification: %+v %v", e, data)
		}
		sequence = e.Sequence
		if cell == score {
			if next(scores, cell, "vm.watch").Sequence != sequence {
				t.Fatal("cell subscription sequence mismatch")
			}
			if !restoring {
				next(mutated, cell, "vm.mutate")
			}
		}
	}

	first := object{"path": "/root/level", "value": 44}
	for _, invalid := range []object{
		{}, {"writes": nil}, {"writes": []object{}}, {"writes": make([]object, 33)},
		{"writes": []object{first}, "extra": false},
		{"writes": []object{first, first}},
		{"writes": []object{first, {"path": scorePath, "value": 1.5}}},
		{"writes": []object{first, {"path": "/root/pid", "value": 0}}},
		{"writes": []object{first, {"path": scorePath, "value": 8, "extra": 1}}},
		{"writes": []object{first, {"path": "/root/player/../level", "value": 7}}},
	} {
		_, err := s.invoke("batch", invalid)
		expectVMInvalid(t, err)
	}
	s.expect("root", "level", "7")
	s.expect("player", "score", "100")
	if s.read("root", "level").Revision != 0 || s.read("player", "score").Revision != 0 {
		t.Fatal("invalid write advanced revision")
	}
	quiet()
	e := s.action("batch", vmWrites(-2147483648, 2147483647))
	type row struct {
		Path  string
		Value int
	}
	values := decodeVM[[]row](t, e.Value)
	if e.UndoID == "" || !slices.Equal(values, []row{{"/root/level", -2147483648}, {scorePath, 2147483647}}) {
		t.Fatalf("bad typed transaction receipt: %+v %v", e, values)
	}
	s.expect("root", "level", "-2147483648")
	s.expect("player", "score", "2147483647")
	watch(level, false)
	watch(score, false)
	quiet()
	if s.backend != "unreal" && s.backend != "unity" {
		s.gc()
	}
	rev := uint64(0)
	_, err := s.driver.Write(ctx, graph.Write{Cell: level, Value: json.RawMessage("99"), Expected: &rev})
	expectVMInvalid(t, err)
	nested := s.set("player", "score", "55")
	watch(score, false)
	expectVMInvalid(t, s.driver.Rollback(ctx, e.UndoID))
	s.expect("root", "level", "-2147483648")
	s.expect("player", "score", "55")
	quiet()
	s.undo(nested)
	watch(score, true)
	s.undo(e.UndoID)
	s.expect("root", "level", "7")
	s.expect("player", "score", "100")
	watch(level, true)
	watch(score, true)
	expectVMInvalid(t, s.driver.Rollback(ctx, e.UndoID))
	quiet()
	// A no-op can have a receipt but must not announce a field change.
	id := s.set("root", "level", "7")
	s.undo(id)
	quiet()
	recipe := s.action("recipe.apply", object{"path": scorePath, "value": 21})
	watch(score, false)
	s.undo(recipe.UndoID)
	watch(score, true)
	quiet()
	cancel()
	for _, ch := range []<-chan graph.Event{all, scores, mutated, other} {
		select {
		case _, ok := <-ch:
			if ok {
				t.Fatal("watch remained active")
			}
		case <-time.After(3 * time.Second):
			t.Fatal("watch cancellation timed out")
		}
	}
	t.Logf("PID %d committed and restored both signed boundaries, validated filtered watch sequence through %d", s.pid, sequence)
}

// Interleave real graph queries with 16 transactions through the same host.
// A query must see either complete state and the same revision delta on both.
func checkCoherentQueries(t *testing.T, s *vmTest) {
	t.Helper()
	baseLevel := s.read("root", "level").Revision
	baseScore := s.read("player", "score").Revision
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		for range 32 {
			nodes, err := s.driver.Query(ctx, graph.Selector{})
			if err != nil {
				done <- err
				return
			}
			var level, score graph.StateCell
			for _, node := range nodes {
				for _, c := range node.Cells {
					if node.ID == "root" && c.Name == "level" {
						level = c
					} else if node.ID == "player" && c.Name == "score" {
						score = c
					}
				}
			}
			pair := string(level.Value) + "/" + string(score.Value)
			if level.Revision-baseLevel != score.Revision-baseScore || pair != "7/100" && pair != "8/205" {
				done <- fmt.Errorf("partial batch %s, revisions %d/%d", pair, level.Revision, score.Revision)
				return
			}
		}
		done <- nil
	}()
	defer func() {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	for range 16 {
		e := s.action("batch", vmWrites(8, 205))
		s.undo(e.UndoID)
	}
	if s.read("root", "level").Revision != baseLevel+32 || s.read("player", "score").Revision != baseScore+32 {
		t.Fatal("missing transaction revision")
	}
}

// A real Python setter mutates its backing attribute and then throws on
// the second assignment, including once during rollback. The C adapter must
// compensate both while holding the GIL and leave the receipt retryable.
func checkSetterFailure(t *testing.T, exe string) {
	code := []byte(`class Player:
    fail_undo = True
    def __setattr__(self, name, value):
        old = getattr(self, name, None)
        object.__setattr__(self, name, value)
        if name == "score" and value == 222:
            raise ValueError("rejected")
        if name == "score" and old == 333 and value == 100 and self.fail_undo:
            object.__setattr__(self, "fail_undo", False)
            raise ValueError("retry")
level = 7
player = Player()
player.score = 100
`)
	path := filepath.Join(t.TempDir(), "counter.py")
	if err := os.WriteFile(path, code, 0600); err != nil {
		t.Fatal(err)
	}
	s := startVMTest(t, exe, "python", "-launch", path, "-allow-sha256", fmt.Sprintf("%x", sha256.Sum256(code)))
	id := s.set("root", "level", "9")
	_, err := s.invoke("batch", vmWrites(10, 222))
	var rpc *vdp.RPCError
	if !errors.As(err, &rpc) || rpc.Code != -32000 {
		t.Fatalf("expected target setter failure: %v", err)
	}
	s.expect("root", "level", "9")
	s.expect("player", "score", "100")
	if s.read("root", "level").Revision != 1 || s.read("player", "score").Revision != 0 {
		t.Fatal("compensated transaction advanced revisions")
	}
	e := s.action("batch", vmWrites(11, 333))
	err = s.driver.Rollback(t.Context(), e.UndoID)
	if !errors.As(err, &rpc) || rpc.Code != -32000 {
		t.Fatalf("expected transient target undo failure: %v", err)
	}
	s.expect("root", "level", "11")
	s.expect("player", "score", "333")
	if s.read("root", "level").Revision != 2 || s.read("player", "score").Revision != 1 {
		t.Fatal("compensated undo advanced revisions")
	}
	s.undo(e.UndoID)
	s.expect("root", "level", "9")
	s.expect("player", "score", "100")
	s.undo(id)
	s.expect("root", "level", "7")
	s.close()
}
