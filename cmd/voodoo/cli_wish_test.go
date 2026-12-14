package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/runtime"
	"voodoo/internal/target"
	"voodoo/internal/wish"
)

func isolateCLI(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, name := range []string{"LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(name, dir)
	}
	if !strings.HasPrefix(target.DataDir(), dir+string(os.PathSeparator)) {
		t.Fatal("failed to isolate data directory")
	}
}

func TestWishVerifyChecksLockBeforeSession(t *testing.T) {
	isolateCLI(t)
	dir := t.TempDir()
	bundle, err := wish.Compile(t.Context(), wish.Spec{
		ID: "test-signal", Target: "local", Action: "bus.publish",
		Topic: "demo.check", Value: json.RawMessage("123"),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := bundle.Write(dir); err != nil {
		t.Fatal(err)
	}
	reject := func(path string) {
		t.Helper()
		// An unattached target also prevents side effects if validation regresses.
		err := runV3(t.Context(), "wish", []string{"verify", path, "--app", "missing-fixture"})
		if err == nil || !strings.Contains(err.Error(), "lock") {
			t.Fatalf("expected local lock rejection, got %v", err)
		}
	}
	reject(dir)
	if err := runtime.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	got, err := lockedWish(t.Context(), dir)
	if err != nil || !bytes.Equal(got, bundle.Manifest) {
		t.Fatalf("valid wish: %v", err)
	}
	other := filepath.Join(dir, "alternate.toml")
	modified := bytes.ReplaceAll(got, []byte("demo.check"), []byte("demo.changed"))
	if err := os.WriteFile(other, modified, 0600); err != nil {
		t.Fatal(err)
	}
	if err := runtime.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	reject(other)
	if err := os.WriteFile(filepath.Join(dir, "mod.toml"), modified, 0600); err != nil {
		t.Fatal(err)
	}
	reject(dir)
	if _, err := os.Stat(target.DataDir()); !os.IsNotExist(err) {
		t.Fatal("unexpected side effects")
	}
}
