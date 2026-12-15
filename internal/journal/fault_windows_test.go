//go:build windows

package journal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
)

// Deny delete or replacement, while still allowing reads to verify the
// file identity. Closing this handle is the only retry barrier.
func faultPinFile(t *testing.T, path string) func() {
	t.Helper()
	name, err := syscall.UTF16PtrFromString(path)
	must(t, err)
	h, err := syscall.CreateFile(name, syscall.GENERIC_READ, syscall.FILE_SHARE_READ, nil, syscall.OPEN_EXISTING, 0, 0)
	must(t, err)
	closePin := func() {
		if h != syscall.InvalidHandle {
			err := syscall.CloseHandle(h)
			h = syscall.InvalidHandle
			must(t, err)
		}
	}
	t.Cleanup(closePin)
	return closePin
}

func TestFaultJournalSharing(t *testing.T) {
	const sharingViolation = syscall.Errno(32)
	for _, blocked := range []string{"owned.lock", nextName, logName, keyName} {
		t.Run(blocked, func(t *testing.T) {
			ctx := t.Context()
			s := WALStore{Dir: t.TempDir()}
			file := filepath.Join(s.Dir, "owned.lock")
			log := filepath.Join(s.Dir, logName)
			must(t, os.WriteFile(file, []byte("owned"), 0600))
			id, err := s.TrackFile(ctx, "lock", file)
			must(t, err)
			before := readFile(t, log)
			// A leftover next file belongs to an interrupted rotation and
			// must never take precedence over the authoritative log.
			next := filepath.Join(s.Dir, nextName)
			must(t, os.WriteFile(next, []byte("abandoned"), 0600))
			unpin := faultPinFile(t, filepath.Join(s.Dir, blocked))
			report, err := s.Recover(ctx)
			if !errors.Is(err, sharingViolation) || report.Corrupt != 0 {
				t.Fatalf("expected sharing violation: %+v %v", report, err)
			}
			unpin()
			must(t, s.Verify(ctx))
			want := []string{id}
			switch blocked {
			case nextName:
				// Removal and its synced release succeeded. Compaction failed.
				if !slices.Equal(report.Recovered, want) || len(report.Failed) != 0 || !bytes.HasPrefix(readFile(t, log), before) {
					t.Fatalf("lost synced release: %+v", report)
				}
				if _, err := os.Stat(file); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("removal not committed: %v", err)
				}
				want = nil
			case "owned.lock":
				if len(report.Failed) != 1 || report.Failed[id] == "" || len(report.Recovered) != 0 {
					t.Fatalf("missing per-file failure: %+v", report)
				}
			default:
				if len(report.Recovered) != 0 || len(report.Failed) != 0 || !bytes.Equal(before, readFile(t, log)) {
					t.Fatalf("blocked open changed receipts: %+v", report)
				}
			}
			pending, err := s.Pending(ctx)
			must(t, err)
			if len(pending) != len(want) || len(pending) > 0 && (pending[0].ID != id || string(readFile(t, file)) != "owned") {
				t.Fatal("retry would lose ownership or restore a committed receipt")
			}
			retry, err := s.Recover(ctx)
			must(t, err)
			if !slices.Equal(retry.Recovered, want) || retry.Corrupt != 0 || len(retry.Failed) != 0 || len(readFile(t, log)) != 0 {
				t.Fatalf("bad retry: %+v", retry)
			}
			for _, path := range []string{file, next} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("surviving file %s: %v", path, err)
				}
			}
			must(t, s.Verify(ctx))
		})
	}
}
