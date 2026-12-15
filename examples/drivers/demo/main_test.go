package main

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
	sdk "voodoo/sdk/vdp/go"
)

func TestArgumentsAndReplayLimits(t *testing.T) {
	for _, argv := range [][]string{nil, {"--stdio", "extra"}, {"-export"}, {"net", "more"}, {"native", "more"}, {"vm"}, {"vm", "bad"}, {"gfx", "bad"}, {"missing"}} {
		if err := run(argv); err == nil {
			t.Errorf("accepted %v", argv)
		}
	}
	path := filepath.Join(t.TempDir(), "mod.toml")
	if err := os.WriteFile(path, []byte(strings.Repeat("x", 65537)), 0600); err != nil {
		t.Fatal(err)
	}
	c := client{ctx: t.Context()}
	if err := c.replay("vm", path); err == nil || !strings.Contains(err.Error(), "64 KiB") {
		t.Fatal(err)
	}
	if err := c.rollback(graph.Effect{}); err == nil {
		t.Fatal("empty receipt accepted")
	}
	if _, err := c.write("score", make(chan int)); err == nil {
		t.Fatal("unserializable write")
	}
	if _, err := c.invoke("action", args{"x": make(chan int)}); err == nil {
		t.Fatal("unserializable invocation")
	}
}

func TestLampReceipts(t *testing.T) {
	var l lamp
	cell := sdk.Object{"node": "lamp", "name": "power"}
	write := func(value bool, revision float64) string {
		t.Helper()
		result, err := l.handle("state.write", sdk.Object{"cell": cell, "value": value, "expected": revision})
		if err != nil {
			t.Fatal(err)
		}
		return result.(sdk.Object)["undoId"].(string)
	}
	a, b := write(true, 0), write(false, 1)
	if _, err := l.handle("rollback", sdk.Object{"undoId": a}); !errors.Is(err, sdk.Invalid) || l.power || l.revision != 2 {
		t.Fatal(err, l)
	}
	if _, err := l.handle("rollback", sdk.Object{"undoId": b}); err != nil || !l.power || l.revision != 3 {
		t.Fatal(err, l)
	}
	if err := l.undo.Restore(); err != nil || l.power || l.revision != 4 {
		t.Fatal(err, l)
	}
}

func TestDemoStdio(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "demo.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	host, err := vdp.Start(t.Context(), bin, "--stdio")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := host.Close(); err != nil {
			t.Error(err)
		}
	}()
	c := client{ctx: t.Context(), host: host, node: "lamp", exportOnly: true}
	effect, err := c.write("power", true)
	if err != nil || string(effect.Value) != "true" {
		t.Fatal(effect, err)
	}
	if err := c.rollback(effect); err != nil {
		t.Fatal(err)
	}
	cell, err := host.Read(t.Context(), graph.CellRef{Node: "lamp", Name: "power"})
	if err != nil || cell.Revision != 2 || string(cell.Value) != "false" || !json.Valid(cell.Value) {
		t.Fatal(cell, err)
	}
}
