package main

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/target"
)

func TestDriverApplyScopeBeforeSession(t *testing.T) {
	isolateCLI(t)
	recipe := filepath.Join("..", "..", "examples", "drivers", "recipes", "native", "mod.toml")
	args := []string{recipe, "local", "--dry-run", "--json"}
	if err := runApply(t.Context(), nil, args); err != nil {
		t.Fatal(err)
	}
	for _, extra := range [][]string{
		{"--pid=0"}, {"--pid=1"}, {"--pid=1234"}, {"--hwnd=0"}, {"--source=1"},
		{"--room=missing"}, {"--watch"}, {"--asar"}, {"--relaunch"}, {"--isolated"},
		{"--url=http://127.0.0.1/"}, {"--tab=x"}, {"--port=1234"}, {"--timeout=1s"},
		{"--lock"}, {"--", "-backend", "vulkan"},
	} {
		if err := runApply(t.Context(), nil, append(args, extra...)); err == nil {
			t.Errorf("accepted incompatible flags %q", extra)
		}
	}
	if _, err := os.Lstat(target.DataDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("dry run or rejection created local state: %v", err)
	}
}

func TestMalformedDriverHandleCannotResolveDesktop(t *testing.T) {
	isolateCLI(t)
	for _, handle := range []string{"undo_", "undo_native/receipt", "undo_../../outside", "undo_0000"} {
		if err := runUndo(t.Context(), nil, []string{handle}); err == nil {
			t.Errorf("invalid handle %q succeeded", handle)
		}
	}
	if _, err := os.Lstat(target.DataDir()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid handle created local state: %v", err)
	}
}
