package diff

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"voodoo/internal/drivers/fsclip"
	"voodoo/internal/graph"
)

type faultyCells struct {
	*fsclip.Driver
	fault string
}

func (p faultyCells) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	if p.fault == "reject" && w.Cell.Node == "file/b" {
		return graph.Effect{}, errors.New("refused b")
	}
	if p.fault == "mismatch" {
		w.Value = json.RawMessage(`"unexpected"`)
	}
	e, err := p.Driver.Write(ctx, w)
	if p.fault == "lost receipt" {
		e.UndoID = ""
	}
	return e, err
}

func TestCellRestoreAtomicity(t *testing.T) {
	dir, ctx := t.TempDir(), t.Context()
	refs := []graph.CellRef{{Node: "file/a", Name: "text"}, {Node: "file/b", Name: "text"}}
	for _, name := range []string{"a", "b"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
	}
	d, err := fsclip.New(dir, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	}()
	before, err := CaptureCells(ctx, d, refs)
	if err != nil || len(before) != 2 {
		t.Fatal(before, err)
	}
	want := map[string]json.RawMessage{}
	for k := range before {
		want[k] = json.RawMessage(`"changed"`)
	}
	check := func(values map[string]json.RawMessage) {
		t.Helper()
		got, err := CaptureCells(ctx, d, refs)
		if err != nil || !reflect.DeepEqual(got, values) {
			t.Fatal(got, err)
		}
	}
	for _, fault := range []string{"reject", "mismatch", "lost receipt"} {
		if err := RestoreCells(ctx, faultyCells{d, fault}, want); err == nil {
			t.Fatal("undetected", fault)
		}
		check(before)
	}
	for _, v := range []map[string]json.RawMessage{want, want, before} {
		if err := RestoreCells(ctx, d, v); err != nil {
			t.Fatal(err)
		}
		check(v)
	}
	readOnly, err := fsclip.New(dir, false, false)
	if err != nil {
		t.Fatal(err)
	}
	defer readOnly.Close()
	if err := RestoreCells(ctx, readOnly, want); err == nil || !strings.Contains(err.Error(), "read-only") {
		t.Fatal(err)
	}
	bad := graph.CellRef{Node: "missing", Name: "text"}
	for _, rr := range [][]graph.CellRef{{bad}, {{}}, {refs[0], refs[0]}, make([]graph.CellRef, 4097)} {
		if _, err := CaptureCells(ctx, d, rr); err == nil {
			t.Fatal("accepted invalid cell references")
		}
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := CaptureCells(canceled, d, refs); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if RestoreCells(ctx, nil, want) == nil {
		t.Fatal("no provider")
	}
	for _, k := range []string{"{}", `{"name":"text","node":"file/a"}`, `{"node":"missing","name":"text"}`} {
		if RestoreCells(ctx, d, map[string]json.RawMessage{k: json.RawMessage("1")}) == nil {
			t.Errorf("accepted %s", k)
		}
	}
	if RestoreCells(ctx, d, map[string]json.RawMessage{"bad": nil}) == nil {
		t.Fatal("invalid JSON")
	}
	check(before)
}
