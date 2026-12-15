//go:build darwin || linux

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDoctorLinks(t *testing.T) {
	dir, outside := t.TempDir(), t.TempDir()
	link := filepath.Join(dir, "link")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{link, filepath.Join(link, "config")} {
		if c := dataCheck(path); c.Status != "error" {
			t.Fatal(c)
		}
		if c := receiptCheck(filepath.Join(path, "voodoo")); c.Status != "error" {
			t.Fatal(c)
		}
	}
	if err := os.Symlink("absent", filepath.Join(dir, ".voodoo-install.sha256")); err != nil {
		t.Fatal(err)
	}
	if c := receiptCheck(filepath.Join(dir, "voodoo")); c.Status != "error" {
		t.Fatal(c)
	}
}
