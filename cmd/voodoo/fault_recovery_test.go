package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voodoo/internal/chromium"
	"voodoo/internal/electron"
	"voodoo/internal/journal"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

func TestFaultCLIRecovery(t *testing.T) {
	profile := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, profile)
	}
	if dir := target.DataDir(); !strings.HasPrefix(dir, profile+string(filepath.Separator)) {
		t.Fatalf("discovery outside private profile: %s", dir)
	}
	wal := journal.Default()
	ctx := t.Context()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.MkdirAll(wal.Dir, 0700))
	lock := filepath.Join(target.DataDir(), ".sidecar.lock")
	resource := filepath.Join(wal.Dir, "abandoned.lock")
	log := filepath.Join(wal.Dir, "journal.jsonl")
	must(os.WriteFile(resource, []byte("fixture"), 0600))
	id, err := wal.TrackFile(ctx, "lock", resource)
	must(err)
	original, err := os.ReadFile(log)
	must(err)
	intact := func(want []byte) {
		t.Helper()
		data, err := os.ReadFile(log)
		must(err)
		body, err := os.ReadFile(resource)
		must(err)
		if !bytes.Equal(data, want) || string(body) != "fixture" {
			t.Fatal("failed recovery changed evidence")
		}
	}
	if runCLI([]string{"undo", "--recover", "local"}) != 1 {
		t.Fatal("accepted targeted global recovery")
	}
	intact(original)
	func() {
		f, err := sidecar.LockStopped()
		must(err)
		defer func() { must(f.Close()) }()
		// The real CLI normally allows thirty seconds for a stopping owner.
		// Force its context deadline while the OS still holds the lock.
		blocked, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		defer cancel()
		drv := drivers{target.KindElectron: electron.New(), target.KindChromium: chromium.New()}
		err = runUndo(blocked, drv, []string{"--recover"})
		if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "lifecycle is busy") {
			t.Fatalf("missing live lifecycle lock failure: %v", err)
		}
		intact(original)
	}()
	pending, err := wal.Pending(ctx)
	must(err)
	if len(pending) != 1 || pending[0].ID != id {
		t.Fatal("lost original receipt")
	}
	must(os.WriteFile(lock, []byte("stale"), 0600))
	stale := time.Now().Add(-48 * time.Hour)
	must(os.Chtimes(lock, stale, stale))
	data := bytes.Clone(original)
	i := bytes.Index(data, []byte("\"mac\":\""))
	if i < 0 {
		t.Fatal("missing signed frame")
	}
	i += len("\"mac\":\"")
	if data[i] == 'A' {
		data[i] = 'B'
	} else {
		data[i] = 'A'
	}
	must(os.WriteFile(log, data, 0600))
	if runCLI([]string{"undo", "--recover"}) != 1 {
		t.Fatal("accepted a damaged authentication tag")
	}
	intact(data)
	must(os.WriteFile(log, original, 0600))
	must(os.WriteFile(lock, []byte("stale"), 0600))
	must(os.Chtimes(lock, stale, stale))
	for range 2 {
		if runCLI([]string{"undo", "--recover", "--json"}) != 0 {
			t.Fatal("recovery blocked by abandoned lock")
		}
		if _, err := os.Lstat(resource); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("resource survived recovery: %v", err)
		}
		must(wal.Verify(ctx))
		pending, err := wal.Pending(ctx)
		must(err)
		if len(pending) != 0 {
			t.Fatal("receipt survived recovery")
		}
	}
}
