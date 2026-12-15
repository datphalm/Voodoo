//go:build !windows

package pkgmgr

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDestinationParentLink(t *testing.T) {
	outside := t.TempDir()
	alias := filepath.Join(t.TempDir(), "linked")
	check(t, os.Symlink(outside, alias))
	if _, err := Init(t.Context(), filepath.Join(alias, "child", "demo"), "demo"); err == nil {
		t.Fatal("accepted linked parent")
	}
	entries, err := os.ReadDir(outside)
	check(t, err)
	if len(entries) != 0 {
		t.Fatal(entries)
	}
}
