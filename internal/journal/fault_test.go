package journal

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Exercise real file receipts and durable releases. A damaged release cannot
// erase its claim. A different MAC with an intact CRC must stop the entire
// recovery before even an unrelated, authentic resource can be removed.
func TestFaultJournalRecovery(t *testing.T) {
	for _, fault := range []string{"torn-release", "oversize", "wrong-key"} {
		t.Run(fault, func(t *testing.T) {
			ctx := t.Context()
			s := WALStore{Dir: t.TempDir()}
			log := filepath.Join(s.Dir, logName)
			key := filepath.Join(s.Dir, keyName)
			first := filepath.Join(s.Dir, "first.lock")
			last := filepath.Join(s.Dir, "last.tmp")
			must(t, os.WriteFile(first, []byte("locked"), 0600))
			must(t, os.WriteFile(last, []byte("pending"), 0600))
			old, err := s.TrackFile(ctx, "lock", first)
			must(t, err)
			secret := readFile(t, key)
			switch fault {
			case "torn-release":
				must(t, s.Release(ctx, old))
				data := readFile(t, log)
				cut := bytes.IndexByte(data, '\n') + 1
				if cut <= 0 || cut >= len(data) {
					t.Fatal("missing release frame")
				}
				must(t, os.Truncate(log, int64(cut+(len(data)-cut)/2)))
			case "oversize":
				appendBytes(t, log, bytes.Repeat([]byte{'x'}, maxFrame+1))
			}
			current, err := s.TrackFile(ctx, "temp", last)
			must(t, err)
			wantCorrupt := 1
			if fault == "wrong-key" {
				wrong := bytes.Clone(secret)
				wrong[0] ^= 1
				must(t, os.WriteFile(key, wrong, 0600))
				wantCorrupt = 0
			}
			evidence := readFile(t, log)
			if err := s.Verify(ctx); err == nil || !bytes.Equal(evidence, readFile(t, log)) {
				t.Fatal("diagnostics accepted damage or altered the log")
			}
			if fault == "wrong-key" {
				report, err := s.Recover(ctx)
				if err == nil || !strings.Contains(err.Error(), "authentication failed") || len(report.Recovered) != 0 ||
					!bytes.Equal(evidence, readFile(t, log)) || string(readFile(t, first)) != "locked" || string(readFile(t, last)) != "pending" {
					t.Fatalf("unauthenticated cleanup or missing diagnostic: %+v %v", report, err)
				}
				must(t, os.WriteFile(key, secret, 0600))
			}
			report, err := s.Recover(ctx)
			must(t, err)
			if report.Corrupt != wantCorrupt || len(report.Failed) != 0 || !slices.Equal(report.Recovered, []string{current, old}) {
				t.Fatalf("wrong replay order or damage count: %+v", report)
			}
			for _, path := range []string{first, last} {
				if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("surviving resource %q: %v", filepath.Base(path), err)
				}
			}
			must(t, s.Verify(ctx))
			if len(readFile(t, log)) != 0 || !bytes.Equal(secret, readFile(t, key)) {
				t.Fatal("residual WAL records or rotated authentication key")
			}
			again, err := s.Recover(ctx)
			must(t, err)
			if len(again.Recovered) != 0 || again.Corrupt != 0 || len(again.Failed) != 0 {
				t.Fatalf("non-idempotent recovery: %+v", again)
			}
		})
	}
}
