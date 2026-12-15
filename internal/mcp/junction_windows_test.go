//go:build windows

package mcp

import (
	"path/filepath"
	"testing"

	"voodoo/internal/target"
	"voodoo/internal/testdata/junction"
)

func TestStageJunction(t *testing.T) {
	isolateStateDir(t)
	outside := junction.New(t, filepath.Join(target.DataDir(), "mods"))
	if _, err := stageModFile("fixture", false, "private", "void 0"); err == nil {
		t.Fatal("staged through junction")
	}
	junction.Empty(t, outside)
}
