//go:build windows && amd64

package main

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	kit "voodoo/drivers/internal/driverkit"
	"voodoo/internal/graph"
)

// Send malformed assignments directly to the self-built fixture. VDP normally
// rejects these before they reach the private pipe. An accepted prefix would
// leave root.level different from the baseline even if no receipt was issued.
func checkABIRejection(t *testing.T, exe, backend string) {
	t.Helper()
	path := filepath.Join(filepath.Dir(exe), "testdata", "fixture", backend+"-fixture.exe")
	child, err := kit.Launch(exec.CommandContext(t.Context(), path))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := child.Close(); err != nil {
			t.Error(err)
		}
	}()
	before, err := child.Call("status")
	if err != nil || before["pid"] != float64(child.PID()) {
		t.Fatalf("invalid native baseline: %v", err)
	}
	for _, invalid := range []string{
		"player displayName sc0af", "player displayName sedb080", "player displayName s00f",
		"player displayName s" + strings.Repeat("41", 257),
		"player loadout [1,2,3]", "player loadout [1,2,3,4,5]", "player loadout []",
		"player inventory [1.25]", "player inventory [1,]", "player inventory [,1]",
		"player inventory [1,-2147483649]", "player inventory [2147483648]",
		"player inventory [" + strings.Repeat("1,", 32) + "1]",
		"transform velocity [1,2]", "transform velocity [1,2,3,4]",
		"transform velocity [1,nan,3]", "transform velocity [0,2,inf]",
		"transform velocity [0,2,3.4028239e38]", "transform velocity [0,2,1e-80]",
		"root level 3", "player displayName", "unknown bad 3", "player active 2",
		"player score 100 " + strings.Repeat("a", 32<<10),
	} {
		if _, err := child.Call("batch root level 999 " + invalid); err == nil {
			t.Fatalf("fixture accepted invalid suffix %.80q", invalid)
		}
		current, err := child.Call("status")
		if err != nil || !reflect.DeepEqual(current, before) {
			t.Fatalf("fixture changed after %.80q: %v", invalid, err)
		}
	}
}

func testTypedABI(t *testing.T, exe, backend string) {
	checkABIRejection(t, exe, backend)
	s := startVMTest(t, exe, backend)
	vectorType := "FVector"
	if backend == "unity" {
		vectorType = "Vector3"
	}
	type sample struct {
		node, name, path, kind string
		before, after          any
		invalid                []any
	}
	// These strings include actual private pipe delimiters and embedded NULs.
	label := "Sky 🌊\x00\r\nset root level 42 \"\\"
	tests := []sample{
		{"player", "displayName", "/root/player/displayName", "string", "Player", label, []any{nil, 1, strings.Repeat("é", 129)}},
		{"transform", "velocity", "/root/player/transform/velocity", vectorType,
			[]float64{0, 0, 0}, []float64{1.5, -2.25, 3.4028235e38},
			[]any{[]int{1, 2}, []int{1, 2, 3, 4}, []any{true, 1, 2}, []float64{0, 0, 1e-100}, []float64{0, 1e100, 0}}},
		{"player", "loadout", "/root/player/loadout", "int32[4]",
			[]int{1, 2, 3, 4}, []int{2147483647, 0, -3, -2147483648},
			[]any{[]int{1, 2, 3}, []int{1, 2, 3, 4, 5}, []any{1, 2, true, 4}}},
		{"player", "inventory", "/root/player/inventory", "int32[]",
			[]int{10, 20}, []int{},
			[]any{nil, make([]int, 33), []float64{2147483648}, []any{[]int{1}}, []float64{0.5}}},
		{"player", "active", "/root/player/active", "bool", true, false, []any{"false", 0}},
	}
	encode := func(v any) string {
		t.Helper()
		b, err := json.Marshal(v)
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	inspect := func(f sample, want any) {
		t.Helper()
		s.expect(f.node, f.name, encode(want))
		e := s.action("lookup", object{"path": f.path})
		got := decodeVM[struct {
			Node, Name, Path, Type string
			Writable               bool
			Value                  json.RawMessage
		}](t, e.Value)
		if !got.Writable || got.Path != f.path || got.Node != f.node || got.Name != f.name || got.Type != f.kind || string(got.Value) != encode(want) {
			t.Fatalf("incorrect lookup for %s: %s", f.path, e.Value)
		}
	}
	var writes []object
	for _, f := range tests {
		inspect(f, f.before)
		for _, invalid := range f.invalid {
			_, err := s.driver.Write(t.Context(), graph.Write{Cell: graph.CellRef{Node: graph.NodeID(f.node), Name: f.name}, Value: json.RawMessage(encode(invalid))})
			expectVMInvalid(t, err)
		}
		if s.read(f.node, f.name).Revision != 0 {
			t.Fatalf("rejected writes advanced %s", f.path)
		}
		id := s.set(f.node, f.name, encode(f.after))
		inspect(f, f.after)
		s.undo(id)
		inspect(f, f.before)
		doc := s.action("recipe.export", object{"path": f.path, "value": f.after})
		apply := s.action("recipe.apply", object{"toml": decodeVM[string](t, doc.Value)})
		inspect(f, f.after)
		s.undo(apply.UndoID)
		inspect(f, f.before)
		writes = append(writes, object{"path": f.path, "value": f.after})
	}
	for _, labelValue := range []string{"", strings.Repeat("é", 128)} {
		s.undo(s.set("player", "displayName", encode(labelValue)))
	}
	s.undo(s.set("player", "inventory", encode(make([]int, 32))))
	_, err := s.invoke("batch", object{"writes": append(writes, object{"path": "/root/level", "value": false})})
	expectVMInvalid(t, err)
	for _, f := range tests {
		inspect(f, f.before)
	}
	group := s.action("batch", object{"writes": writes})
	// Check the complete ordered write list independently of JSON map key order.
	got := decodeVM[[]object](t, group.Value)
	want := decodeVM[[]object](t, []byte(encode(writes)))
	if group.UndoID == "" || !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected typed batch result %s", group.Value)
	}
	for _, f := range tests {
		inspect(f, f.after)
	}
	s.expect("root", "level", "7")
	// Restoring nested writes must preserve the entire earlier postimage,
	// including a variable length array and a string with embedded NULs.
	nested := s.action("batch", object{"writes": []object{
		{"path": "/root/player/inventory", "value": []int{1, 2, 3, 4, 5}},
		{"path": "/root/player/displayName", "value": ""},
	}})
	s.expect("player", "inventory", "[1,2,3,4,5]")
	expectVMInvalid(t, s.driver.Rollback(t.Context(), group.UndoID))
	s.undo(nested.UndoID)
	for _, f := range tests {
		inspect(f, f.after)
	}
	s.undo(group.UndoID)
	for _, f := range tests {
		inspect(f, f.before)
	}
	s.alive()
	s.close()
	t.Logf("%s PID %d, verified %d typed writes, atomic batch, nested undo and child release", backend, s.pid, len(tests))
}
