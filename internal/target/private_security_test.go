package target

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestPrivateRoot(t *testing.T) {
	base := t.TempDir()
	if _, err := OpenPrivateDir(base, "../escaped", true); err == nil {
		t.Fatal("escaped directory")
	}
	if _, err := OpenPrivateDir(base, "cache/demo", false); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created directory on read")
	}
	root, err := OpenPrivateDir(base, "cache/demo", true)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	for _, name := range []string{".", "..", "a/b", "a\\b", ":stream", "/demo"} {
		if WritePrivate(root, name, nil) == nil {
			t.Errorf("wrote to %q", name)
		}
		if _, err := ReadPrivate(root, name, 5); err == nil {
			t.Errorf("read %q", name)
		}
	}
	for _, v := range []string{"old", "new"} {
		if err := WritePrivate(root, "record", []byte(v)); err != nil {
			t.Fatal(err)
		}
		if got, err := ReadPrivate(root, "record", 3); err != nil || string(got) != v {
			t.Fatal(string(got), err)
		}
	}
	if _, err := ReadPrivate(root, "record", 2); err == nil {
		t.Fatal("exceeded size limit")
	}
	if runtime.GOOS != "windows" {
		for _, n := range []string{".", "record"} {
			st, err := root.Lstat(n)
			if err != nil || st.Mode().Perm()&0077 != 0 {
				t.Error("permissions too broad", n, err)
			}
		}
	}
}

func TestPrivateRootRejectsSymlinks(t *testing.T) {
	base := t.TempDir()
	out := t.TempDir()
	if err := os.Symlink(out, filepath.Join(base, "link")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := OpenPrivateDir(base, "link/demo", true); err == nil {
		t.Fatal("followed directory link")
	}
	if _, err := os.Stat(filepath.Join(out, "demo")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created external directory")
	}
	root, err := OpenPrivateDir(base, ".", false)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	if err := WritePrivate(root, "record", []byte("old")); err != nil {
		t.Fatal(err)
	}
	if err := root.Symlink("record", "alias"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPrivate(root, "alias", 8); err == nil {
		t.Fatal("followed file link")
	}
	if err := WritePrivate(root, "alias", nil); err == nil {
		t.Fatal("replaced file link")
	}
}
