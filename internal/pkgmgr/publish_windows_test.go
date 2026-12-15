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

// Init has no journal hook. Open the newly written lock at the first
// cancellation check in its audit, before publication.
type initReader struct {
	context.Context
	t      *testing.T
	dir    string
	reader *os.File
}

func (c *initReader) Err() error {
	if c.reader == nil {
		names, err := filepath.Glob(filepath.Join(c.dir, tempPrefix+"*", "voodoo.lock"))
		check(c.t, err)
		if len(names) == 1 {
			c.reader, err = os.Open(names[0])
			check(c.t, err)
			c.t.Cleanup(func() { _ = c.reader.Close() })
			time.AfterFunc(75*time.Millisecond, func() { _ = c.reader.Close() })
		}
	}
	return c.Context.Err()
}

func TestInitTransientReader(t *testing.T) {
	parent := t.TempDir()
	dest := filepath.Join(parent, "demo")
	synctest.Test(t, func(t *testing.T) {
		ctx := &initReader{Context: t.Context(), t: t, dir: parent}
		_, err := Init(ctx, dest, "")
		check(t, err)
		if ctx.reader == nil {
			t.Fatal("missing staged lock reader")
		}
	})
	_, err := Verify(t.Context(), PackageRef{Source: dest})
	check(t, err)
	if entries, err := os.ReadDir(parent); err != nil || len(entries) != 1 {
		t.Fatalf("unexpected stage residue: %v %v", entries, err)
	}
}

func TestPullPublication(t *testing.T) {
	archive, err := Pack(t.Context(), project(t), "")
	check(t, err)
	ref := PackageRef{Source: archive.Path, SHA256: archive.SHA256}
	for _, change := range []string{"brief", "blocked", "cancel", "competing destination", "edited", "replaced"} {
		t.Run(change, func(t *testing.T) {
			parent, err := filepath.EvalSymlinks(t.TempDir())
			check(t, err)
			dest := filepath.Join(parent, "demo")
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				var r Receipt
				var reader *os.File
				var aborted bool
				opts := PullOptions{
					Dest:        dest,
					BeforeStage: func(initial Receipt) error { r = initial; return nil },
					BeforeInstall: func(full Receipt) error {
						if full.Identity != r.Identity || full.Stage != r.Stage || full.SHA256 == "" || full.SHA256 == archive.SHA256 {
							return errors.New("invalid staging receipt")
						}
						r = full
						var err error
						name := filepath.Join(parent, r.Stage)
						if change != "brief" {
							name = filepath.Join(name, "mod.js")
						}
						reader, err = os.Open(name)
						return err
					},
					Abort: func() error { aborted = true; return nil },
				}
				result := make(chan error, 1)
				start := time.Now()
				go func() { _, err := Pull(ctx, ref, opts); result <- err }()
				// First rename has encountered the held reader.
				synctest.Wait()
				if reader == nil {
					t.Fatalf("did not open reader: %v", <-result)
				}
				defer reader.Close()
				tmp := filepath.Join(parent, r.Stage)
				entry := filepath.Join(tmp, "mod.js")
				switch change {
				case "brief":
					time.AfterFunc(75*time.Millisecond, func() { _ = reader.Close() })
				case "cancel":
					cancel()
					check(t, reader.Close())
				case "competing destination":
					check(t, os.WriteFile(dest, []byte("unrelated"), 0600))
					time.AfterFunc(75*time.Millisecond, func() { _ = reader.Close() })
				case "edited":
					check(t, reader.Close())
					check(t, os.WriteFile(entry, []byte("user edit"), 0600))
				case "replaced":
					check(t, reader.Close())
					check(t, os.Rename(tmp, tmp+".saved"))
					_, err := Pull(t.Context(), ref, PullOptions{Dest: tmp})
					check(t, err)
				}
				err := <-result
				if change == "brief" {
					check(t, err)
					if aborted {
						t.Fatal("successful install aborted")
					}
					check(t, Undo(t.Context(), r))
				} else if err == nil {
					t.Fatal("unexpected publication")
				}
				if change == "competing destination" {
					if !aborted || string(read(t, dest)) != "unrelated" {
						t.Fatal("did not preserve competing path and release owned stage")
					}
				} else if _, e := os.Lstat(dest); !errors.Is(e, fs.ErrNotExist) {
					t.Fatalf("unexpected destination: %v", e)
				}
				switch change {
				case "blocked":
					var op *os.LinkError
					if aborted || !errors.As(err, &op) || op.Old != tmp || op.New != dest ||
						!errors.Is(err, syscall.ERROR_ACCESS_DENIED) || !strings.Contains(err.Error(), "cleanup incomplete") ||
						time.Since(start) > time.Second {
						t.Fatalf("lost blocked stage or original error: %v", err)
					}
					check(t, reader.Close())
					// A failed publication must leave a recoverable claim and
					// an intact tree, including the files that were not held.
					check(t, Undo(t.Context(), r))
					check(t, Undo(t.Context(), r))
				case "cancel":
					if !errors.Is(err, context.Canceled) || !aborted || time.Since(start) != 0 {
						t.Fatalf("missed cancellation: %v", err)
					}
				case "edited", "replaced":
					if !errors.Is(err, ErrChanged) || !errors.Is(Undo(t.Context(), r), ErrChanged) {
						t.Fatalf("stage change missed: %v", err)
					}
					if got := string(read(t, entry)); change == "edited" && got != "user edit" {
						t.Fatal("lost edited file")
					}
					return
				}
				if _, e := os.Lstat(tmp); !errors.Is(e, fs.ErrNotExist) {
					t.Fatalf("stage remained: %v", e)
				}
			})
		})
	}
}
