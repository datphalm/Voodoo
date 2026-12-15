//go:build windows

package session

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestTrustedDriverDiscovery(t *testing.T) {
	// Use the self-built test executable to exercise loader path and sharing
	// checks. The resolver never starts it. The host E2E runs real drivers.
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	exe, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	const name = "voodoo-driver-native.exe"
	path := filepath.Join(root, name)
	if err := os.WriteFile(path, exe, 0700); err != nil {
		t.Fatal(err)
	}
	reject := func(id string) {
		t.Helper()
		if found, release, err := trustedDriver(id, "native"); err == nil {
			release()
			t.Fatalf("unexpected trusted path %q", found)
		}
	}
	t.Setenv("PATH", root)
	for _, dir := range []string{t.TempDir(), ".", "", `C:relative`, `\\127.0.0.1\share`, root + ":stream"} {
		t.Setenv("VOODOO_DRIVER_DIR", dir)
		reject("native")
	}
	t.Setenv("VOODOO_DRIVER_DIR", root)
	reject("../native")
	reject("unknown")
	reject("native") // A driver with no private fixture tree is incomplete.
	fixtures := filepath.Join(root, "testdata", "fixture")
	if err := os.MkdirAll(fixtures, 0700); err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(fixtures, "native-fixture.exe")
	if err := os.WriteFile(child, exe, 0700); err != nil {
		t.Fatal(err)
	}
	check := func(path string) {
		t.Helper()
		found, release, err := trustedDriver("native", "native")
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		if found != path {
			t.Fatalf("resolved %q, want %q", found, path)
		}
		f, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err == nil {
			f.Close()
			t.Fatal("writable executable while pinned")
		}
		const sharingViolation syscall.Errno = 32
		if !errors.Is(err, sharingViolation) {
			t.Fatal(err)
		}
		if err := os.Rename(path, path+".moved"); !errors.Is(err, sharingViolation) {
			t.Fatalf("executable rename while pinned: %v", err)
		}
	}
	check(path)
	alias := filepath.Join(root, "alias.exe")
	if err := os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	reject("native")
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fixtures, "unrelated.dll"), nil, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(filepath.Join(fixtures, "unrelated.dll"), alias); err != nil {
		t.Fatal(err)
	}
	check(path)
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(child, alias); err != nil {
		t.Fatal(err)
	}
	reject("native")
	if err := os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(root, "native")
	if err := os.Mkdir(sub, 0700); err != nil {
		t.Fatal(err)
	}
	reject("native") // An incomplete bundle must not fall back to a sibling.
	nested := filepath.Join(sub, name)
	if err := os.Rename(path, nested); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(filepath.Join(root, "testdata"), filepath.Join(sub, "testdata")); err != nil {
		t.Fatal(err)
	}
	check(nested)
}
