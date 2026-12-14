package journal

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestVerifyReadOnly(t *testing.T) {
	ctx := t.Context()
	s := WALStore{Dir: filepath.Join(t.TempDir(), "private"), Restore: func(context.Context, ResourceClaim) error {
		t.Fatal("verification must not replay receipts")
		return nil
	}}
	if err := s.Verify(ctx); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("absent store: %v", err)
	}
	if _, err := os.Lstat(s.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created a directory during verification")
	}
	must(t, os.Mkdir(s.Dir, 0700))
	if err := s.Verify(ctx); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unused store: %v", err)
	}
	if files, err := os.ReadDir(s.Dir); err != nil || len(files) != 0 {
		t.Fatal("created files during verification", files, err)
	}
	l, err := s.open(ctx)
	must(t, err)
	blocked, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	err = s.Verify(blocked)
	cancel()
	l.close()
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("verification did not respect writer lock: %v", err)
	}
	must(t, s.Verify(ctx))
	must(t, s.Claim(ctx, claim("verify")))
	path := filepath.Join(s.Dir, logName)
	keyPath := filepath.Join(s.Dir, keyName)
	log, key := readFile(t, path), readFile(t, keyPath)
	must(t, s.Verify(ctx))

	expectInvalid := func() {
		t.Helper()
		if err := s.Verify(ctx); err == nil || errors.Is(err, os.ErrNotExist) {
			t.Fatalf("damaged store reported as valid or absent: %v", err)
		}
	}
	appendBytes(t, path, log[:len(log)/2])
	before := readFile(t, path)
	expectInvalid()
	if !bytes.Equal(before, readFile(t, path)) || !bytes.Equal(key, readFile(t, keyPath)) {
		t.Fatal("diagnostics changed journal evidence")
	}
	must(t, os.WriteFile(path, log, 0600))
	must(t, os.Remove(keyPath))
	expectInvalid()
	if _, err := os.Lstat(keyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected key regeneration")
	}
	must(t, os.WriteFile(keyPath, key, 0600))
	must(t, os.Remove(path))
	expectInvalid()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("unexpected log creation")
	}
	must(t, os.WriteFile(path, nil, 0600))
	must(t, os.Truncate(keyPath, 4))
	expectInvalid()
	if !bytes.Equal(key[:4], readFile(t, keyPath)) {
		t.Fatal("truncated key was repaired while diagnosing")
	}
}
