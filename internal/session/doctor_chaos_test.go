package session

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/journal"
)

func TestDoctorWALIntegrity(t *testing.T) {
	isolatedData(t)
	ctx := t.Context()
	wal := journal.Default()
	check := func(want string) {
		t.Helper()
		data, err := Doctor(ctx)
		if err != nil {
			t.Fatal(err)
		}
		var status struct{ WAL string }
		if err := json.Unmarshal(data, &status); err != nil || status.WAL != want || bytes.Contains(data, []byte("private-receipt")) {
			t.Fatalf("want %s without receipt details, got %q (%v)", want, data, err)
		}
	}
	check("absent")
	if _, err := os.Lstat(wal.Dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("doctor created a WAL")
	}
	if err := wal.Claim(ctx, journal.ResourceClaim{ID: "private-receipt", Kind: "test"}); err != nil {
		t.Fatal(err)
	}
	check("verified")
	if err := os.Truncate(filepath.Join(wal.Dir, "journal.jsonl"), 7); err != nil {
		t.Fatal(err)
	}
	check("error")
}
