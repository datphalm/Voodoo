package runtime_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	rt "voodoo/internal/runtime"
)

func TestLockCoversCompleteMod(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "data"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(name, value string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	locked := func() []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "voodoo.lock"))
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	write("mod.toml", "[mod]\nid='locked'\n")
	write("mod.js", "voodoo.style('body {}')")
	write("data/mock", "abc")
	if err := rt.VerifyLock(dir); err == nil {
		t.Fatal("missing lock accepted")
	}
	if err := rt.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	before := locked()
	var record rt.LockFile
	if json.Unmarshal(before, &record) != nil || record.Version != 1 || len(record.Files) != 3 || record.Files["data/mock"] != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(string(before))
	}
	if err := rt.WriteLock(dir); err != nil || !bytes.Equal(before, locked()) {
		t.Fatal("nondeterministic lock", err)
	}
	if err := rt.VerifyLock(dir); err != nil {
		t.Fatal(err)
	}
	write("data/mock", "bad")
	if err := rt.VerifyLock(dir); err == nil {
		t.Fatal("changed content accepted")
	}
	write("data/mock", "abc")
	write("extra", "")
	if err := rt.VerifyLock(dir); err == nil {
		t.Fatal("unlisted file accepted")
	}
	if err := os.Remove(filepath.Join(dir, "extra")); err != nil {
		t.Fatal(err)
	}
	write("voodoo.lock", "{\"version\":1,"+string(before[1:]))
	if err := rt.VerifyLock(dir); err == nil {
		t.Fatal("duplicate key accepted")
	}
	write("voodoo.lock", string(before))
	if err := os.Remove(filepath.Join(dir, "mod.js")); err != nil {
		t.Fatal(err)
	}
	if err := rt.VerifyLock(dir); err == nil {
		t.Fatal("missing entry accepted")
	}
}

func TestLockIsBoundToOpenDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "mod.toml"), []byte("[mod]\nid='test'"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rt.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "voodoo.lock")
	saved := filepath.Join(t.TempDir(), "saved")
	if err := os.Rename(lock, saved); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(saved, lock); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if rt.VerifyLock(dir) == nil {
		t.Fatal("accepted a linked lock")
	}
}

func TestLockRejectsInvalidRootsAndSizeChanges(t *testing.T) {
	dir := t.TempDir()
	if rt.WriteLock(filepath.Join(dir, "missing")) == nil || rt.WriteLock(dir) == nil {
		t.Fatal("locked directory without manifest")
	}
	file := filepath.Join(dir, "mod.toml")
	if err := os.WriteFile(file, []byte("[mod]\nid='small'"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := rt.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(file, 128<<20+1); err != nil {
		t.Fatal(err)
	}
	if rt.VerifyLock(dir) == nil || rt.WriteLock(dir) == nil {
		t.Fatal("oversized content accepted")
	}
	if err := os.Truncate(file, 0); err != nil {
		t.Fatal(err)
	}
	if err := os.Truncate(filepath.Join(dir, "voodoo.lock"), 1<<20+1); err != nil {
		t.Fatal(err)
	}
	if rt.VerifyLock(dir) == nil {
		t.Fatal("oversized lock accepted")
	}
}
