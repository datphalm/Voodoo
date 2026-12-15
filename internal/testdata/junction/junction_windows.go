//go:build windows

// Package junction creates real directory reparse points under test profiles.
// This complements file and directory symlink tests on hosts without the
// privilege to create symbolic links.
package junction

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// New creates an empty external directory and links the supplied test path to
// it. Remove the junction itself before the temporary directories are cleaned.
func New(t *testing.T, alias string) string {
	t.Helper()
	outside := t.TempDir()
	if err := os.MkdirAll(filepath.Dir(alias), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(alias); !os.IsNotExist(err) {
		t.Fatalf("junction destination must be new: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		`$ErrorActionPreference='Stop'; New-Item -ItemType Junction -Path $env:TEST_JUNCTION -Target $env:TEST_OUTSIDE | Out-Null`)
	cmd.Env = append(cmd.Environ(), "TEST_JUNCTION="+alias, "TEST_OUTSIDE="+outside)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("create junction: %v: %s", err, out)
	}
	t.Cleanup(func() {
		if err := os.Remove(alias); err != nil {
			t.Error(err)
		}
	})
	to, err := os.Stat(outside)
	if err != nil {
		t.Fatal(err)
	}
	through, err := os.Stat(alias)
	if err != nil || !os.SameFile(to, through) {
		t.Fatalf("junction does not reach test destination: %v", err)
	}
	return outside
}

func Empty(t *testing.T, outside string) {
	t.Helper()
	if list, err := os.ReadDir(outside); err != nil || len(list) != 0 {
		t.Fatalf("external directory changed: %v, %v", list, err)
	}
}
