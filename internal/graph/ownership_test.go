package graph_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/drivers/fsclip"
	"voodoo/internal/graph"
)

func TestRegistrySerializesIndependentWriters(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := fsclip.New(dir, false, true)
	if err != nil {
		t.Fatal(err)
	}
	r := graph.NewRegistry(nil)
	defer r.Close()
	if err := r.Register(p); err != nil {
		p.Close()
		t.Fatal(err)
	}
	ref := graph.CellRef{Node: "fsclip/file/data", Name: "text"}
	ctx := t.Context()
	write := func(owner, value string) (graph.Effect, error) {
		t.Helper()
		cell, err := r.Read(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(value)
		return r.Write(graph.WithOwner(ctx, owner), graph.Write{Cell: ref, Value: raw, Expected: &cell.Revision})
	}
	a, err := write("a", "1")
	if err != nil || a.UndoID == "" {
		t.Fatal(a, err)
	}
	b, err := write("a", "2")
	if err != nil || b.UndoID == "" {
		t.Fatal(b, err)
	}
	if _, err := write("b", "bad"); err == nil {
		t.Fatal("writer conflict ignored")
	}
	if r.Rollback(ctx, a.UndoID) == nil {
		t.Fatal("out-of-order rollback")
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "2" {
		t.Fatal(string(got), err)
	}
	for _, id := range []string{b.UndoID, a.UndoID} {
		if err := r.Rollback(ctx, id); err != nil {
			t.Fatal(err)
		}
	}
	c, err := write("b", "3")
	if err != nil {
		t.Fatal(err)
	}
	if err := r.Rollback(ctx, c.UndoID); err != nil {
		t.Fatal(err)
	}
	if r.Rollback(ctx, c.UndoID) == nil {
		t.Fatal("duplicate receipt")
	}
	if _, err := r.Invoke(ctx, graph.Action{Node: ref.Node, Name: "save"}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "before" {
		t.Fatal(string(got), err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.Query(canceled, graph.Selector{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, id := range []graph.NodeID{"missing", "absent/cell"} {
		if _, err := r.Read(ctx, graph.CellRef{Node: id}); !errors.Is(err, graph.ErrProvider) {
			t.Fatal(err)
		}
		if _, err := r.Invoke(ctx, graph.Action{Node: id}); !errors.Is(err, graph.ErrProvider) {
			t.Fatal(err)
		}
		if !errors.Is(r.Rollback(ctx, string(id)), graph.ErrProvider) {
			t.Fatal(id)
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Read(ctx, ref); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
}
