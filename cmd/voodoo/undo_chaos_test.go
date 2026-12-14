package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/electron"
	"voodoo/internal/journal"
	"voodoo/internal/target"
)

// Scope resolution to an offline test installation. Everything after scan
// uses the real CLI, Electron restore, session and journal implementations.
type undoFixture struct {
	*electron.Driver
	app target.App
}

func (d undoFixture) Scan(context.Context) ([]target.App, error) { return []target.App{d.app}, nil }

func TestUndoCommandsAgainstDisposableInstallation(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "APPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, root)
	}
	d := undoFixture{electron.New(), target.App{ID: "undo-test-fixture", Kind: target.KindElectron, ResourcesDir: root, HasUnpackedApp: true}}
	ctx := t.Context()
	path := filepath.Join(root, "app", "package.json")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(`{"name":"fixture","main":"index.js"}`)
	if err := os.WriteFile(path, original, 0600); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(root, "noop.js")
	if err := os.WriteFile(script, []byte("void 0"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"target", []string{d.app.ID, "--json"}},
		{"all", nil},
		{"crash", []string{"--recover"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res, err := d.Inject(ctx, d.app, target.InjectOptions{Mode: target.ModeAsar, ScriptPath: script})
			if err != nil {
				t.Fatal(err)
			}
			if tc.name == "crash" {
				if err := target.DeletePatch(d.app.ID); err != nil {
					t.Fatal(err)
				}
			}
			if err := runUndo(ctx, d, tc.args); err != nil {
				t.Fatal(err)
			}
			if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
				t.Fatal("wrong restored bytes", err)
			}
			for _, p := range []string{res.Patch.BootFilePath, res.Patch.BackupPath} {
				if _, err := os.Lstat(p); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("patch debris", p, err)
				}
			}
			if claims, err := journal.Default().Pending(ctx); err != nil || len(claims) != 0 {
				t.Fatal("unreleased claims", claims, err)
			}
			if err := runUndo(ctx, d, []string{"--recover"}); err != nil {
				t.Fatal("non-idempotent recovery", err)
			}
		})
	}
}
