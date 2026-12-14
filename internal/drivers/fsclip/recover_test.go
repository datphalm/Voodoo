package fsclip

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

func owned(t *testing.T) journal.WALStore {
	t.Helper()
	dir := t.TempDir()
	for _, k := range []string{"LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(k, dir)
	}
	t.Setenv("VOODOO_VDP_OWNED", "1")
	w := journal.Default()
	if !strings.HasPrefix(w.Dir, dir+string(os.PathSeparator)) {
		t.Fatal("test WAL escaped temporary root")
	}
	w.Restore = func(ctx context.Context, c journal.ResourceClaim) error {
		if c.Kind != "fsclip" {
			return errors.New("unexpected claim kind")
		}
		return Recover(ctx, c.Receipt)
	}
	return w
}

func pending(t *testing.T, w journal.WALStore, n int) []journal.ResourceClaim {
	t.Helper()
	claims, err := w.Pending(t.Context())
	if err != nil || len(claims) != n {
		t.Fatalf("wanted %d pending claims, got %d: %v", n, len(claims), err)
	}
	return claims
}

func TestOwnedFileRecovery(t *testing.T) {
	ctx := t.Context()
	wal := owned(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "note")
	put(t, path, "before-private")
	d := watchPath(t, dir, true)
	const id = "file/note"
	original, err := d.files.read("note")
	if err != nil {
		t.Fatal(err)
	}
	first := mutate(t, d, id, "after-private")
	pending(t, wal, 1)
	if err := d.Rollback(ctx, first.UndoID); err != nil {
		t.Fatal(err)
	}
	pending(t, wal, 0)
	mutate(t, d, id, "after-private")
	mutate(t, d, id, "nested-private")
	claims := pending(t, wal, 2)
	if nodes, err := d.Query(ctx, graph.Selector{}); err != nil || len(nodes) != 1 || nodes[0].ID != id {
		t.Fatal(nodes, err)
	}
	raw, err := os.ReadFile(filepath.Join(wal.Dir, "journal.jsonl"))
	if err != nil || strings.Contains(string(raw), "-private") {
		t.Fatal("file content exposed in receipt", err)
	}
	// Drop volatile receipts as a killed driver would.
	d.undo = nil
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	checkFile(t, path, "nested-private")
	report, err := wal.Recover(ctx)
	if err != nil || len(report.Recovered) != 2 || report.Recovered[0] != claims[1].ID {
		t.Fatal(report, err)
	}
	pending(t, wal, 0)
	if err := Recover(ctx, claims[0].Receipt); err != nil {
		t.Fatal(err)
	}
	if report, err = wal.Recover(ctx); err != nil || len(report.Recovered) != 0 {
		t.Fatal(report, err)
	}
	checkFile(t, path, "before-private")
	reopened := watchPath(t, path, false)
	after, err := reopened.files.read("note")
	if err != nil || after.stamp != original.stamp {
		t.Fatal("original identity not restored", err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 {
		t.Fatal("orphaned backup", entries, err)
	}
}

func TestRecoveryRejectsFileConflict(t *testing.T) {
	ctx := t.Context()
	wal := owned(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "note")
	replacement := filepath.Join(dir, "other")
	put(t, path, "base")
	d := watchPath(t, path, true)
	mutate(t, d, "file/note", "after")
	c := pending(t, wal, 1)[0]
	put(t, path, "someone else")
	if err := Recover(ctx, c.Receipt); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	checkFile(t, path, "someone else")
	put(t, path, "after")
	if err := os.Rename(path, replacement); err != nil {
		t.Fatal(err)
	}
	put(t, path, "after")
	if _, err := wal.Recover(ctx); !errors.Is(err, errChanged) {
		t.Fatal("same contents, different identity", err)
	}
	pending(t, wal, 1)
	checkFile(t, path, "after")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	backup := filepath.Join(dir, ".voodoo-"+c.ID+".prev")
	put(t, backup, "modified backup")
	if err := Recover(ctx, c.Receipt); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	put(t, backup, "base")
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	pending(t, wal, 0)
	checkFile(t, path, "base")
}

func TestPreparationFailure(t *testing.T) {
	wal := owned(t)
	path := filepath.Join(t.TempDir(), "note")
	put(t, path, "original")
	d := watchPath(t, path, true)
	if err := os.MkdirAll(filepath.Dir(wal.Dir), 0700); err != nil {
		t.Fatal(err)
	}
	put(t, wal.Dir, "block directory")
	ref := graph.CellRef{Node: "file/note", Name: "text"}
	if _, err := d.Write(t.Context(), graph.Write{Cell: ref, Value: json.RawMessage(`"new"`)}); err == nil {
		t.Fatal("mutation without WAL")
	}
	checkFile(t, path, "original")
}

func TestFilePreconditions(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "note")
	put(t, path, "original")
	d := watchPath(t, dir, true)
	ctx := t.Context()
	before, err := d.files.read("note")
	if err != nil {
		t.Fatal(err)
	}
	r := &recovery{Key: strings.Repeat("k", 26)}
	blocked := filepath.Join(dir, ".voodoo-"+r.Key+".next")
	put(t, blocked, "unrelated")
	if _, err := d.files.replace(ctx, "file/note", before, "new", r); !errors.Is(err, os.ErrExist) {
		t.Fatal(err)
	}
	checkFile(t, blocked, "unrelated")
	if err := os.Remove(blocked); err != nil {
		t.Fatal(err)
	}
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := d.files.replace(dead, "file/note", before, "new", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	checkFile(t, path, "original")
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if nodes, err := d.Query(ctx, graph.Selector{}); err != nil || len(nodes) != 0 {
		t.Fatal(nodes, err)
	}
	if _, err := d.files.replace(ctx, "file/note", before, "new", nil); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := d.files.read("note"); !errors.Is(err, errChanged) {
		t.Fatal(err)
	}
	if _, err := d.files.read("../note"); err == nil {
		t.Fatal("escaped root")
	}
	if err := d.files.root.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Query(ctx, graph.Selector{}); err == nil {
		t.Fatal("closed root")
	}
	d.files.root = nil
}

func TestInterruptedStage(t *testing.T) {
	wal := owned(t)
	ctx := t.Context()
	dir := t.TempDir()
	path := filepath.Join(dir, "note")
	put(t, path, "base")
	d := watchPath(t, path, true)
	if err := d.refresh(ctx); err != nil {
		t.Fatal(err)
	}
	r, err := d.prepare(ctx, "file/note", d.current["file/note"], "after")
	if err != nil {
		t.Fatal(err)
	}
	stage := filepath.Join(dir, ".voodoo-"+r.Key+".next")
	put(t, stage, "partial")
	if _, err := wal.Recover(ctx); !errors.Is(err, errChanged) {
		t.Fatal("unidentified stage removed", err)
	}
	s, err := d.files.read(filepath.Base(stage))
	if err != nil {
		t.Fatal(err)
	}
	r.Result.Identity = s.Identity
	if err := r.record(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(path, filepath.Join(dir, ".voodoo-"+r.Key+".prev")); err != nil {
		t.Fatal(err)
	}
	if _, err := wal.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	checkFile(t, path, "base")
	dead, cancel := context.WithCancel(ctx)
	cancel()
	if err := Recover(dead, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, data := range []json.RawMessage{nil, []byte("{}"), []byte(`{"key":"abcdefghijklmnopqrstuvwxyz","path":"relative","Original":{"identity":"x"}}`)} {
		if err := Recover(ctx, data); err == nil {
			t.Fatal("bad receipt")
		}
	}
}

func TestRecoveryRespectsPermissionChanges(t *testing.T) {
	wal := owned(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "note")
	put(t, path, "original")
	// On Unix the process umask must not narrow permissions silently.
	if err := os.Chmod(path, 0660); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	mode := info.Mode().Perm()
	d := watchPath(t, path, true)
	fx := mutate(t, d, "file/note", "edited")
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != mode {
		t.Fatal("write changed file mode", info, err)
	}
	claim := pending(t, wal, 1)[0]
	for _, candidate := range []string{path, filepath.Join(dir, ".voodoo-"+claim.ID+".prev")} {
		if err := os.Chmod(candidate, 0444); err != nil {
			t.Fatal(err)
		}
		err := Recover(t.Context(), claim.Receipt)
		if resetErr := os.Chmod(candidate, mode); resetErr != nil {
			t.Fatal(resetErr)
		}
		if !errors.Is(err, errChanged) {
			t.Fatalf("accepted external permission change: %v", err)
		}
		checkFile(t, path, "edited")
	}
	if err := d.Rollback(t.Context(), fx.UndoID); err != nil {
		t.Fatal(err)
	}
	pending(t, wal, 0)
	checkFile(t, path, "original")
}
