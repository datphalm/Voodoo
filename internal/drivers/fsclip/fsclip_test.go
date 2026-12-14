package fsclip

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"voodoo/internal/graph"
)

func put(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func checkFile(t *testing.T, path, data string) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil || string(b) != data {
		t.Fatalf("%q got %q: %v", path, b, err)
	}
}

func watchPath(t *testing.T, path string, writable bool) *Driver {
	t.Helper()
	d, err := New(path, false, writable)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := d.Close(); err != nil {
			t.Error(err)
		}
	})
	return d
}

func next(t *testing.T, ch <-chan graph.Event) graph.Event {
	t.Helper()
	select {
	case ev, ok := <-ch:
		if !ok {
			t.Fatal("watch stopped")
		}
		return ev
	case <-time.After(3 * time.Second):
		t.Fatal("no notification")
	}
	return graph.Event{}
}

func mutate(t *testing.T, d *Driver, id graph.NodeID, data string) graph.Effect {
	t.Helper()
	value, _ := json.Marshal(data)
	fx, err := d.Write(t.Context(), graph.Write{Cell: graph.CellRef{Node: id, Name: "text"}, Value: value})
	if err != nil || string(fx.Value) != string(value) || fx.UndoID == "" {
		t.Fatalf("write: %+v, %v", fx, err)
	}
	return fx
}

func TestDirectory(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "note.txt")
	put(t, path, "first")
	put(t, filepath.Join(dir, "picture.bin"), "bin\x00ary")
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	put(t, filepath.Join(dir, "sub", "nested.txt"), "private")
	d := watchPath(t, dir, true)
	nodes, err := d.Query(ctx, graph.Selector{})
	if err != nil || len(nodes) != 2 || nodes[0].Name != "note.txt" || !nodes[0].Cells[0].Writable || len(nodes[1].Cells) != 1 {
		t.Fatalf("%+v: %v", nodes, err)
	}
	if want := fmt.Sprintf("\"%x\"", sha256.Sum256([]byte("bin\x00ary"))); string(nodes[1].Cells[0].Value) != want {
		t.Fatal(nodes[1])
	}
	ref := graph.CellRef{Node: nodes[0].ID, Name: "text"}
	cell, err := d.Read(ctx, ref)
	if err != nil || string(cell.Value) != `"first"` {
		t.Fatal(cell, err)
	}
	sub, stop := context.WithCancel(ctx)
	events, err := d.Subscribe(sub, graph.Subscription{Cells: []graph.CellRef{ref}, Topics: []string{"state.*"}, Selector: graph.Selector{CSS: "file[name=note.txt]"}})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	diffs, err := d.Subscribe(ctx, graph.Subscription{Topics: []string{"graph.changed"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, data := range []string{"one", "second", "final"} {
		put(t, path, data)
	}
	if e := next(t, events); e.Topic != "state.changed" || e.Cell != "text" || string(e.Data) != `"final"` || e.Node != ref.Node {
		t.Fatal(e)
	}
	if e := next(t, diffs); e.Diff == nil || len(e.Diff.Updated) != 1 || e.Diff.Updated[0].ID != ref.Node {
		t.Fatal(e)
	}
	if _, err := d.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage(`"stale"`), Expected: &cell.Revision}); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	temp := filepath.Join(dir, "new.txt")
	put(t, temp, "new")
	if e := next(t, diffs); e.Diff == nil || len(e.Diff.Added) != 1 || e.Diff.Added[0].ID != "file/new.txt" {
		t.Fatal(e)
	}
	if err := os.Remove(temp); err != nil {
		t.Fatal(err)
	}
	if e := next(t, diffs); e.Diff == nil || len(e.Diff.Removed) != 1 || e.Diff.Removed[0] != "file/new.txt" {
		t.Fatal(e)
	}
	stop()
	select {
	case e, ok := <-events:
		if ok {
			t.Fatalf("unexpected duplicate or filtered event %+v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("watch not canceled")
	}
}

func TestRollback(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "one")
	put(t, path, "base")
	other := filepath.Join(dir, "two")
	put(t, other, "unrelated")
	d := watchPath(t, path, true)
	const id = "file/one"
	n, err := d.Query(ctx, graph.Selector{})
	if err != nil || len(n) != 1 || n[0].ID != id {
		t.Fatal(n, err)
	}
	ch, err := d.Subscribe(ctx, graph.Subscription{Topics: []string{"state.changed"}})
	if err != nil {
		t.Fatal(err)
	}
	first := mutate(t, d, id, "A")
	if e := next(t, ch); e.Node != id || e.Cell != "text" || string(e.Data) != `"A"` {
		t.Fatal(e)
	}
	second := mutate(t, d, id, "B")
	if err := d.Rollback(ctx, first.UndoID); err == nil {
		t.Fatal("out-of-order restore")
	}
	checkFile(t, path, "B")
	if err := d.Rollback(ctx, second.UndoID); err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, "A")
	put(t, path, "outside edit")
	if err := d.Rollback(ctx, first.UndoID); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	checkFile(t, path, "outside edit")
	put(t, path, "A")
	if err := d.Rollback(ctx, first.UndoID); err != nil {
		t.Fatal(err)
	}
	if err := d.Rollback(ctx, first.UndoID); err == nil {
		t.Fatal("duplicate receipt")
	}
	checkFile(t, path, "base")
	mutate(t, d, id, "restore on close")
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, "base")
	checkFile(t, other, "unrelated")
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 2 {
		t.Fatal(entries, err)
	}
	if _, err := d.Query(ctx, graph.Selector{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
	if _, err := d.Subscribe(ctx, graph.Subscription{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
}

func TestCloseConflict(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	put(t, a, "before")
	put(t, b, "before")
	d, err := New(dir, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	older := mutate(t, d, "file/one", "older")
	mutate(t, d, "file/two", "restore")
	if err := d.Rollback(t.Context(), older.UndoID); err != nil {
		t.Fatal(err)
	}
	mutate(t, d, "file/one", "A")
	mutate(t, d, "file/one", "B")
	put(t, a, "user")
	if err := d.Close(); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	checkFile(t, a, "user")
	checkFile(t, b, "before")
}

func TestValidation(t *testing.T) {
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "one")
	for _, input := range []string{"", path} {
		if d, err := New(input, false, false); err == nil {
			d.Close()
			t.Fatalf("accepted %q", input)
		}
	}
	put(t, path, "base")
	d := watchPath(t, dir, true)
	readonly := watchPath(t, path, false)
	ref := graph.CellRef{Node: "file/one", Name: "text"}
	good := graph.Write{Cell: ref, Value: json.RawMessage(`"new"`)}
	if _, err := readonly.Write(ctx, good); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal("read-only write")
	}
	for _, s := range []string{`null`, `42`, `false`, `"nul\u0000"`, `"` + strings.Repeat("x", maxFilesBytes+1) + `"`, "", string([]byte{255})} {
		if _, err := d.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage(s)}); err == nil {
			t.Fatal("accepted invalid text")
		}
	}
	for _, id := range []graph.NodeID{"clipboard", "file/../one", "file/nope", "file/one/.."} {
		bad := graph.CellRef{Node: id, Name: "text"}
		if _, err := d.Read(ctx, bad); err == nil {
			t.Fatal(id)
		}
		if _, err := d.Write(ctx, graph.Write{Cell: bad, Value: good.Value}); err == nil {
			t.Fatal(id)
		}
	}
	if _, err := d.Invoke(ctx, graph.Action{}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	for _, s := range []graph.Subscription{{Selector: graph.Selector{CSS: "["}}, {Cells: make([]graph.CellRef, 257)}, {Topics: make([]string, 65)}} {
		if _, err := d.Subscribe(ctx, s); err == nil {
			t.Fatal("invalid subscription")
		}
	}
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.Write(dead, good); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := d.Read(dead, ref); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := d.Rollback(dead, "id"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	checkFile(t, path, "base")
	put(t, path, strings.Repeat("x", maxFilesBytes+1))
	if _, err := d.Query(ctx, graph.Selector{}); !errors.Is(err, errSize) {
		t.Fatal(err)
	}
	put(t, path, strings.Repeat("x", maxFilesBytes))
	put(t, filepath.Join(dir, "two"), "x")
	if _, err := d.Query(ctx, graph.Selector{}); !errors.Is(err, errSize) {
		t.Fatal(err)
	}
	for i := range maxEntries {
		put(t, filepath.Join(dir, fmt.Sprint(i)), "")
	}
	if _, err := d.Query(ctx, graph.Selector{}); !errors.Is(err, errSize) {
		t.Fatal(err)
	}
}

func TestConcurrentClose(t *testing.T) {
	dir := t.TempDir()
	d := watchPath(t, dir, false)
	var wg sync.WaitGroup
	for range 8 {
		sub, cancel := context.WithCancel(t.Context())
		ch, err := d.Subscribe(sub, graph.Subscription{})
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		wg.Go(func() {
			cancel()
			for range ch {
			}
		})
	}
	for range 4 {
		wg.Go(func() {
			if err := d.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestOverflowClosesSlowSubscribers(t *testing.T) {
	d := watchPath(t, t.TempDir(), false)
	ch, err := d.Subscribe(t.Context(), graph.Subscription{})
	if err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	for i := 1; i <= 40; i++ {
		d.emit("file/one", sample{revision: uint64(i)})
	}
	d.mu.Unlock()
	if n := len(ch); n != cap(ch) {
		t.Fatalf("buffered %d", n)
	}
	for range cap(ch) {
		<-ch
	}
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("lost event gap")
		}
	default:
		t.Fatal("stalled subscriber")
	}
}
