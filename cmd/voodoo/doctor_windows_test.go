//go:build windows && amd64

package main

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestDoctorMissingFixtureFiles(t *testing.T) {
	// Windows can rebuild ProgramFiles for a new child. Override it in
	// this process so the missing-runtime check is deterministic.
	dir := filepath.Join(t.TempDir(), "private-missing-install")
	for _, key := range []string{"JAVA_HOME", "ProgramFiles", "VOODOO_DRIVER_DIR"} {
		t.Setenv(key, dir)
	}
	want := map[string]bool{
		"CoreCLR": true, "JVM": true,
		"Fixture gfx": true, "Fixture vm": true,
		"Fixture native": true, "Fixture net": true,
	}
	for _, c := range fixtureChecks() {
		if strings.Contains(c.Detail+c.Fix, filepath.Base(dir)) {
			t.Fatal("disclosed a configured path")
		}
		if want[c.Name] {
			if c.Status != "idle" || c.Fix == "" {
				t.Fatalf("missing optional component: %+v", c)
			}
			delete(want, c.Name)
		}
	}
	if len(want) != 0 {
		t.Fatalf("omitted checks: %v", want)
	}
}
