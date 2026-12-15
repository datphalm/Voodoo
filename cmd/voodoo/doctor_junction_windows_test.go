package main

import (
	"path/filepath"
	"testing"

	"voodoo/internal/testdata/junction"
)

func TestDoctorJunction(t *testing.T) {
	alias := filepath.Join(t.TempDir(), "redirect")
	outside := junction.New(t, alias)
	for _, path := range []string{alias, filepath.Join(alias, "config")} {
		if c := dataCheck(path); c.Status != "error" {
			t.Fatal(c)
		}
		if c := receiptCheck(filepath.Join(path, "voodoo.exe")); c.Status != "error" {
			t.Fatal(c)
		}
	}
	junction.Empty(t, outside)
}
