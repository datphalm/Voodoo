package journal

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"voodoo/internal/target"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func claim(id string) ResourceClaim {
	return ResourceClaim{ID: id, Kind: "uia", Target: "owned", Receipt: json.RawMessage(`{"old":"before","set":"after"}`)}
}

func readFile(t testing.TB, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

func appendBytes(t testing.TB, path string, data []byte) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	must(t, err)
	_, err = f.Write(data)
	must(t, errors.Join(err, f.Close()))
}

func TestRecoveryOrderAndRetry(t *testing.T) {
	if Default().Dir != filepath.Join(target.DataDir(), "journal") {
		t.Fatal("wrong default path")
	}
	ctx := t.Context()
	var attempts []string
	busy := errors.New("still busy")
	s := WALStore{Dir: filepath.Join(t.TempDir(), "wal"), Restore: func(_ context.Context, c ResourceClaim) error {
		attempts = append(attempts, c.ID)
		if !bytes.Equal(c.Receipt, claim(c.ID).Receipt) || c.Target != "owned" {
			t.Fatal(c)
		}
		if c.ID == "b" && len(attempts) < 4 {
			return busy
		}
		return nil
	}}
	for _, id := range []string{"a", "b", "old", "c", "a"} {
		must(t, s.Claim(ctx, claim(id)))
	}
	for range 2 {
		must(t, s.Release(ctx, "old"))
	}
	pending, err := s.Pending(ctx)
	must(t, err)
	if len(pending) != 3 || pending[0].ID != "b" || pending[1].ID != "c" || pending[2].ID != "a" {
		t.Fatal(pending)
	}
	report, err := s.Recover(ctx)
	if !errors.Is(err, busy) || len(report.Failed) != 1 || report.Failed["b"] != busy.Error() || !slices.Equal(report.Recovered, []string{"a", "c"}) || !slices.Equal(attempts, []string{"a", "c", "b"}) {
		t.Fatal(report, err, attempts)
	}
	pending, err = s.Pending(ctx)
	must(t, err)
	if len(pending) != 1 || pending[0].ID != "b" {
		t.Fatal(pending)
	}
	report, err = s.Recover(ctx)
	must(t, err)
	if !slices.Equal(report.Recovered, []string{"b"}) {
		t.Fatal(report)
	}
	report, err = s.Recover(ctx)
	must(t, err)
	if len(report.Recovered) != 0 || len(attempts) != 4 || len(readFile(t, filepath.Join(s.Dir, logName))) != 0 {
		t.Fatal(report, attempts)
	}
}

func TestTornTailAndCorruptCRC(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir(), Restore: func(context.Context, ResourceClaim) error { return nil }}
	path := filepath.Join(s.Dir, logName)
	must(t, s.Claim(ctx, claim("first")))
	first := readFile(t, path)
	var corrupt frame
	must(t, json.Unmarshal(first, &corrupt))
	corrupt.CRC ^= 1
	raw, err := json.Marshal(corrupt)
	must(t, err)
	appendBytes(t, path, append(raw, '\n'))
	appendBytes(t, path, first[:len(first)/2])
	large := claim("large")
	large.Receipt = json.RawMessage(`"` + strings.Repeat("a", 128<<10) + `"`)
	must(t, s.Claim(ctx, large))
	appendBytes(t, path, bytes.Repeat([]byte("!"), maxFrame+1))
	must(t, s.Claim(ctx, claim("last")))
	must(t, s.Release(ctx, "last"))
	data := readFile(t, path)
	must(t, os.Truncate(path, int64(len(data)-10)))
	must(t, os.WriteFile(filepath.Join(s.Dir, nextName), []byte("aborted rotation"), 0600))
	report, err := s.Recover(ctx)
	must(t, err)
	if report.Corrupt != 4 || !slices.Equal(report.Recovered, []string{"last", "large", "first"}) {
		t.Fatal(report)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, nextName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("stale staging file", err)
	}
	report, err = s.Recover(ctx)
	must(t, err)
	if report.Corrupt != 0 || len(report.Recovered) != 0 {
		t.Fatal(report)
	}
}

func TestForgedReceiptFailsClosed(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir(), Restore: func(context.Context, ResourceClaim) error { t.Fatal("unauthenticated restore"); return nil }}
	must(t, s.Claim(ctx, claim("good")))
	path := filepath.Join(s.Dir, logName)
	var f frame
	must(t, json.Unmarshal(readFile(t, path), &f))
	f.Entry = bytes.Replace(f.Entry, []byte("good"), []byte("fake"), 1)
	f.CRC = crc32.ChecksumIEEE(f.Entry)
	original, err := json.Marshal(f)
	must(t, err)
	must(t, os.WriteFile(path, original, 0600))
	if _, err := s.Pending(ctx); err == nil {
		t.Fatal("forged pending receipt")
	}
	if _, err := s.Recover(ctx); err == nil || !bytes.Equal(original, readFile(t, path)) {
		t.Fatal("accepted or discarded modified WAL")
	}
	must(t, os.Truncate(filepath.Join(s.Dir, keyName), 4))
	if err := s.Claim(ctx, claim("lost")); err == nil {
		t.Fatal("wrote with broken key")
	}
	if !bytes.Equal(original, readFile(t, path)) {
		t.Fatal("destroyed evidence")
	}
}

func TestRecoveryCancellationAndWriterLock(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	for _, id := range []string{"a", "b", "c"} {
		must(t, s.Claim(ctx, claim(id)))
	}
	if report, err := s.Recover(ctx); err == nil || len(report.Failed) != 3 {
		t.Fatal(report, err)
	}
	l, err := s.open(ctx)
	must(t, err)
	blocked, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	err = s.Claim(blocked, claim("unexpected"))
	l.close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("writer entered locked store", err)
	}
	interrupted, stop := context.WithCancel(ctx)
	defer stop()
	s.Restore = func(_ context.Context, c ResourceClaim) error { stop(); return nil }
	report, err := s.Recover(interrupted)
	if !errors.Is(err, context.Canceled) || !slices.Equal(report.Recovered, []string{"c"}) {
		t.Fatal(report, err)
	}
	if _, err = s.Pending(interrupted); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err = s.Recover(interrupted); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.Restore = func(context.Context, ResourceClaim) error { return nil }
	report, err = s.Recover(ctx)
	must(t, err)
	if !slices.Equal(report.Recovered, []string{"b", "a"}) {
		t.Fatal(report)
	}
}

func TestMalformedRecordsAndBounds(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	for _, c := range []ResourceClaim{
		{}, claim("\x00"), claim("\n"), claim(strings.Repeat("a", 257)),
		{ID: "a", Kind: "driver", PID: 99}, {ID: "a", Kind: "socket", Path: "private"},
		{ID: "a", Kind: "custom", Receipt: json.RawMessage("{")},
		{ID: "a", Kind: "custom", Receipt: json.RawMessage(`"` + strings.Repeat("x", maxFrame-2) + `"`)},
		{ID: "a", Kind: "custom", Receipt: make([]byte, maxFrame+1)},
	} {
		if err := s.Claim(ctx, c); err == nil {
			t.Fatalf("accepted invalid claim %q", c.ID)
		}
	}
	if err := s.Release(ctx, ""); err == nil {
		t.Fatal("empty release")
	}
	l, err := s.open(ctx)
	must(t, err)
	if _, _, err = l.read(ctx, iotest.ErrReader(io.ErrUnexpectedEOF)); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, _, err = l.pending(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	l.close()
	path := filepath.Join(s.Dir, logName)
	must(t, s.Claim(ctx, claim("kept")))
	must(t, os.Truncate(path, maxLog))
	must(t, s.Claim(ctx, claim("added")))
	entries, err := s.Pending(ctx)
	must(t, err)
	if len(entries) != 2 || entries[0].ID != "kept" || entries[1].ID != "added" {
		t.Fatal(entries)
	}
	must(t, os.Truncate(path, maxLog+1))
	if _, err = s.Recover(ctx); err == nil {
		t.Fatal("accepted oversized WAL")
	}
}

func TestConcurrentWriters(t *testing.T) {
	const workers = 6
	const count = 8
	s := WALStore{Dir: t.TempDir()}
	ctx := t.Context()
	var wg sync.WaitGroup
	for i := range workers {
		wg.Go(func() {
			for j := range count {
				id := fmt.Sprintf("%d-%d", i, j)
				if err := s.Claim(ctx, claim(id)); err != nil {
					t.Error(err)
					return
				}
				if j%2 == 0 {
					if err := s.Release(ctx, id); err != nil {
						t.Error(err)
						return
					}
				}
			}
		})
	}
	wg.Wait()
	seen := make(map[string]bool)
	s.Restore = func(_ context.Context, c ResourceClaim) error {
		if seen[c.ID] {
			t.Errorf("repeated claim %q", c.ID)
		}
		seen[c.ID] = true
		return nil
	}
	report, err := s.Recover(ctx)
	must(t, err)
	if len(seen) != workers*count/2 || report.Corrupt != 0 {
		t.Fatal(report)
	}
	for i := range workers {
		for j := range count {
			id := fmt.Sprintf("%d-%d", i, j)
			if seen[id] != (j%2 == 1) {
				t.Fatalf("lost or spurious claim %s", id)
			}
		}
	}
}

func FuzzWAL(f *testing.F) {
	key := []byte("fixed corpus authentication key")
	newLedger := func() *ledger { return &ledger{mac: hmac.New(sha256.New, key)} }
	l := newLedger()
	a, _ := l.encode(WALEntry{Kind: Claim, Resource: claim("x")})
	b, _ := l.encode(WALEntry{Kind: Release, Resource: ResourceClaim{ID: "x"}})
	f.Add(a)
	f.Add(bytes.Join([][]byte{a, b, a[:len(a)/2]}, nil))
	f.Add([]byte("{bad}\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > maxFrame {
			return
		}
		l := newLedger()
		entries, _, err := l.read(t.Context(), bytes.NewReader(data))
		if err != nil {
			return
		}
		var replay bytes.Buffer
		for _, e := range entries {
			if e.Kind != Claim || !validEntry(e) {
				t.Fatal("invalid pending entry")
			}
			line, err := l.encode(e)
			must(t, err)
			replay.Write(line)
		}
		again, corrupt, err := l.read(t.Context(), &replay)
		must(t, err)
		if corrupt != 0 || len(entries) != len(again) {
			t.Fatal("unstable compaction")
		}
		for i, e := range again {
			if e.Resource.ID != entries[i].Resource.ID || !bytes.Equal(e.Resource.Receipt, entries[i].Resource.Receipt) {
				t.Fatal("receipt changed")
			}
		}
	})
}

func BenchmarkWALCodec(b *testing.B) {
	l := ledger{mac: hmac.New(sha256.New, make([]byte, 32))}
	e := WALEntry{At: time.Now().UTC(), Kind: Claim, Resource: claim("bench")}
	b.ReportAllocs()
	for b.Loop() {
		line, err := l.encode(e)
		if err != nil {
			b.Fatal(err)
		}
		if _, ok, err := l.decode(line); err != nil || !ok {
			b.Fatal(err)
		}
	}
}
func TestRollbackFailurePreservesReceiptAndReleases(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	for _, id := range []string{"ok", "retry"} {
		must(t, s.Claim(ctx, claim(id)))
	}
	s.Restore = func(_ context.Context, c ResourceClaim) error {
		if c.ID == "retry" {
			clear(c.Receipt)
			return os.ErrPermission
		}
		return nil
	}
	if report, err := s.Recover(ctx); !errors.Is(err, os.ErrPermission) || !slices.Equal(report.Recovered, []string{"ok"}) {
		t.Fatal(report, err)
	}
	pending, err := s.Pending(ctx)
	must(t, err)
	if len(pending) != 1 || !bytes.Equal(pending[0].Receipt, claim("retry").Receipt) {
		t.Fatal("lost receipt for retry", pending)
	}
	next := filepath.Join(s.Dir, nextName)
	must(t, os.Mkdir(next, 0700))
	s.Restore = func(context.Context, ResourceClaim) error { return nil }
	if report, err := s.Recover(ctx); err == nil || !slices.Equal(report.Recovered, []string{"retry"}) {
		t.Fatal(report, err)
	}
	pending, err = s.Pending(ctx)
	must(t, err)
	if len(pending) != 0 {
		t.Fatal("compaction failure lost a committed release")
	}
	must(t, os.Remove(next))
	report, err := s.Recover(ctx)
	must(t, err)
	if len(report.Recovered) != 0 {
		t.Fatal("restored twice")
	}
}

func TestClosedLogAndAbortedRotation(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: t.TempDir()}
	must(t, s.Claim(ctx, claim("active")))
	l, err := s.open(ctx)
	must(t, err)
	defer l.close()
	if err := l.rotate([]WALEntry{{Kind: Claim}}); err == nil {
		t.Fatal("accepted invalid rotation")
	}
	pending, _, err := l.pending(ctx)
	must(t, err)
	if len(pending) != 1 || pending[0].Resource.ID != "active" {
		t.Fatal(pending)
	}
	if _, err := l.root.Lstat(nextName); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
	must(t, l.log.Close())
	if err := l.append(ctx, pending[0]); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
	if err := l.rotate(pending); !errors.Is(err, os.ErrClosed) {
		t.Fatal(err)
	}
}
