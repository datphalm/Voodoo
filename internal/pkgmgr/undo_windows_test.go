package pkgmgr

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"testing/synctest"
	"time"
)

func heldInstall(t *testing.T, file string) (Receipt, *os.File) {
	t.Helper()
	var r Receipt
	_, err := Pull(t.Context(), PackageRef{Source: project(t)}, PullOptions{
		Dest:          filepath.Join(t.TempDir(), "installed"),
		BeforeInstall: func(got Receipt) error { r = got; return nil },
	})
	check(t, err)
	// A normal Windows reader omits FILE_SHARE_DELETE. A file inside the
	// tree blocks a directory rename too, with ERROR_ACCESS_DENIED.
	f, err := os.Open(filepath.Join(r.Path, file))
	check(t, err)
	t.Cleanup(func() { _ = f.Close() })
	return r, f
}

func TestUndoTransientReader(t *testing.T) {
	for _, file := range []string{"mod.js", "voodoo.lock", "."} {
		t.Run(file, func(t *testing.T) {
			r, f := heldInstall(t, file)
			synctest.Test(t, func(t *testing.T) {
				time.AfterFunc(15*time.Millisecond, func() { _ = f.Close() })
				check(t, Undo(t.Context(), r))
				if _, err := os.Stat(r.Path); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("install remained after undo: %v", err)
				}
			})
			check(t, Undo(t.Context(), r))
		})
	}
}

func TestUndoHeldDirectory(t *testing.T) {
	r, f := heldInstall(t, ".")
	entry := filepath.Join(r.Path, "mod.js")
	before := string(read(t, entry))
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		time.AfterFunc(time.Millisecond, cancel)
		if err := Undo(ctx, r); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancellation lost: %v", err)
		}
		start := time.Now()
		err := Undo(t.Context(), r)
		var op *os.LinkError
		if !errors.As(err, &op) || op.Old != r.Path || !errors.Is(err, syscall.Errno(32)) {
			t.Fatalf("lost permanent sharing violation: %v", err)
		}
		if elapsed := time.Since(start); elapsed <= 0 || elapsed > time.Second {
			t.Fatalf("unexpected retry duration: %v", elapsed)
		}
	})
	check(t, f.Close())
	if string(read(t, entry)) != before {
		t.Fatal("blocked undo changed data")
	}
	check(t, Undo(t.Context(), r))
}

func TestUndoRechecksAfterReader(t *testing.T) {
	for _, change := range []string{"modified", "replaced", "occupied tomb"} {
		t.Run(change, func(t *testing.T) {
			r, f := heldInstall(t, "mod.js")
			tomb := filepath.Join(filepath.Dir(r.Path), r.Stage+".deleting")
			entry := filepath.Join(r.Path, "mod.js")
			saved := r.Path + ".saved"
			synctest.Test(t, func(t *testing.T) {
				result := make(chan error, 1)
				go func() { result <- Undo(t.Context(), r) }()
				// Wait for the first failed rename to enter its backoff.
				synctest.Wait()
				check(t, f.Close())
				switch change {
				case "modified":
					check(t, os.WriteFile(entry, []byte("user edit"), 0600))
				case "replaced":
					check(t, os.Rename(r.Path, saved))
					_, err := Pull(t.Context(), PackageRef{Source: saved}, PullOptions{Dest: r.Path})
					check(t, err)
				case "occupied tomb":
					check(t, os.WriteFile(tomb, []byte("unrelated"), 0600))
				}
				if err := <-result; !errors.Is(err, ErrChanged) {
					t.Fatalf("unexpected undo result: %v", err)
				}
			})
			if _, err := os.Stat(entry); err != nil {
				t.Fatal("moved the changed directory", err)
			}
			if change == "modified" && string(read(t, entry)) != "user edit" {
				t.Fatal("lost user edit")
			}
			if change == "occupied tomb" {
				if string(read(t, tomb)) != "unrelated" {
					t.Fatal("overwrote an unrelated tomb")
				}
			} else if _, err := os.Stat(tomb); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("unexpected tombstone: %v", err)
			}
		})
	}
}

func TestUndoRenameChecksHandleAndDestination(t *testing.T) {
	// Exercise the final rename itself, after any earlier path checks.
	base := filepath.Join(t.TempDir(), strings.Repeat("a", 140), strings.Repeat("b", 110))
	from := filepath.Join(base, "package-π")
	to := filepath.Join(base, "removed")
	check(t, os.MkdirAll(from, 0700))
	id, err := identity(from)
	check(t, err)
	if err := renameDirectory(t.Context(), from, to, "another installation"); !errors.Is(err, ErrChanged) {
		t.Fatalf("identity mismatch: %v", err)
	}
	check(t, os.WriteFile(to, []byte("unrelated"), 0600))
	if err := renameDirectory(t.Context(), from, to, id); err == nil || string(read(t, to)) != "unrelated" {
		t.Fatalf("did not preserve destination: %v", err)
	}
	check(t, os.Remove(to))
	check(t, renameDirectory(t.Context(), from, to, id))
	if got, err := identity(to); err != nil || got != id {
		t.Fatalf("unexpected moved directory %q: %v", got, err)
	}
}
