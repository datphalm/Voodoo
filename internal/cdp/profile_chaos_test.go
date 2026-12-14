package cdp

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"voodoo/internal/target"
)

func TestIsolatedProfileBoundaries(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "HOME", "XDG_CONFIG_HOME", "APPDATA"} {
		t.Setenv(key, root)
	}
	dir := ProfileDir("demo")
	for _, id := range []string{"", ".", "..", "../next", "a/b", "a\\b", "bad:", "dot.", "space "} {
		if err := checkProfile(id, ProfileDir(id), true); err == nil {
			t.Fatalf("accepted unsafe profile %q", id)
		}
	}
	if err := checkProfile("demo", root, true); err == nil {
		t.Fatal("accepted non-profile destination")
	}
	if err := checkProfile("demo", dir, false); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("reuse created a missing profile", err)
	}
	if samePath("profile", "PROFILE") != (runtime.GOOS == "windows") {
		t.Fatal("wrong path comparison for host platform")
	}
	if err := checkProfile("demo", dir, true); err != nil {
		t.Fatal(err)
	}
	if err := checkProfile("demo", dir, false); err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0700 {
			t.Fatal("profile is not private", st, err)
		}
		if err := os.Chmod(dir, 0770); err != nil {
			t.Fatal(err)
		}
		if err := checkProfile("demo", dir, false); err == nil {
			t.Fatal("accepted group-writable profile")
		}
	}
	active := filepath.Join(dir, "DevToolsActivePort")
	if err := os.WriteFile(active, []byte("9222\n"+strings.Repeat("x", 4096)), 0600); err != nil {
		t.Fatal(err)
	}
	if ActivePort(dir) != 0 {
		t.Fatal("accepted oversized port file")
	}
	t.Run("linked parent", func(t *testing.T) {
		parent := filepath.Dir(dir)
		if err := os.Rename(parent, parent+".saved"); err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		if err := os.Symlink(outside, parent); err != nil {
			if runtime.GOOS == "windows" {
				t.Skipf("cannot create symlink: %v", err)
			}
			t.Fatal(err)
		}
		for _, kind := range []target.Kind{target.KindChromium, target.KindElectron} {
			_, err := Launch(t.Context(), target.App{ID: "demo", Kind: kind}, target.AttachOptions{Isolated: true}, dir, nil, nil)
			if err == nil || !strings.Contains(err.Error(), "without links") {
				t.Fatal("linked parent accepted", err)
			}
		}
		if entries, err := os.ReadDir(outside); err != nil || len(entries) != 0 {
			t.Fatal("created files outside isolated root", entries, err)
		}
	})
}
