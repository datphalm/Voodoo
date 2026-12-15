//go:build windows

package audit_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/cdp"
	"voodoo/internal/journal"
	"voodoo/internal/target"
	"voodoo/internal/testdata/junction"
	"voodoo/internal/wish"
)

func TestDirectoryJunctions(t *testing.T) {
	t.Run("private-root", func(t *testing.T) {
		base := t.TempDir()
		path := filepath.Join(base, "redirect")
		outside := junction.New(t, path)
		for _, pair := range [][2]string{{base, "redirect/test"}, {path, "test"}} {
			if root, err := target.OpenPrivateDir(pair[0], pair[1], true); err == nil {
				root.Close()
				t.Fatal("private root opened a redirected path")
			}
		}
		junction.Empty(t, outside)
	})
	t.Run("wish", func(t *testing.T) {
		output := filepath.Join(t.TempDir(), "wish output")
		outside := junction.New(t, output)
		b := wish.Bundle{Manifest: []byte("[mod]\n")}
		if err := b.Write(output); err == nil {
			t.Fatal("wrote mod to a junction")
		}
		junction.Empty(t, outside)
	})
	t.Run("profile", func(t *testing.T) {
		t.Setenv("LOCALAPPDATA", t.TempDir())
		dir := cdp.ProfileDir("demo")
		outside := junction.New(t, filepath.Dir(dir))
		for _, kind := range []target.Kind{target.KindChromium, target.KindElectron} {
			// No executable is specified. The profile guard must reject the
			// path before anything can be launched.
			_, err := cdp.Launch(t.Context(), target.App{ID: "demo", Kind: kind}, target.AttachOptions{Isolated: true}, dir, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "without links") {
				t.Fatalf("wrong profile error: %v", err)
			}
		}
		junction.Empty(t, outside)
	})
	t.Run("journal", func(t *testing.T) {
		store := journal.WALStore{Dir: filepath.Join(t.TempDir(), "journal")}
		outside := junction.New(t, store.Dir)
		if err := os.WriteFile(filepath.Join(outside, "keep"), []byte("preserve"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := store.TrackFile(t.Context(), "temp", filepath.Join(store.Dir, "keep")); err == nil {
			t.Fatal("claimed external file through redirected journal")
		}
		if files, err := os.ReadDir(outside); err != nil || len(files) != 1 {
			t.Fatalf("new journal files outside root: %v %v", files, err)
		}
		if got, err := os.ReadFile(filepath.Join(outside, "keep")); err != nil || string(got) != "preserve" {
			t.Fatal("external file changed", err)
		}
	})
}
