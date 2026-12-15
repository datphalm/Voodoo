//go:build windows

package driverkit

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLaunchPin(t *testing.T) {
	program, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	image, err := os.ReadFile(program)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "local app.exe")
	digest := fmt.Sprintf("%x", sha256.Sum256(image))
	if err = os.WriteFile(path, image, 0700); err != nil {
		t.Fatal(err)
	}
	reject := func(name, hash string) {
		t.Helper()
		o := LaunchOptions{path: name, digest: hash}
		defer o.Close()
		if _, err := o.Pin(".exe"); err == nil {
			t.Fatalf("pinned unapproved %q", name)
		}
		if o.verified {
			t.Fatal("failed pin kept verified state")
		}
	}
	for _, invalid := range []string{"", "local app.exe", dir + "\\..\\" + filepath.Base(dir) + "\\local app.exe", path + ":alias.exe", `\\server\share\local app.exe`, `\\?\C:\sample.exe`} {
		reject(invalid, digest)
	}
	for _, invalid := range []string{"", strings.Repeat("!", 64), strings.Repeat("0", 64)} {
		reject(path, invalid)
	}
	alias := filepath.Join(dir, "another.exe")
	if err = os.Link(path, alias); err != nil {
		t.Fatal(err)
	}
	reject(path, digest)
	if err = os.Remove(alias); err != nil {
		t.Fatal(err)
	}
	o := LaunchOptions{path: path, digest: strings.ToUpper(digest)}
	defer o.Close()
	for range 2 {
		if actual, err := o.Pin(".exe"); err != nil || actual != path {
			t.Fatal(actual, err)
		}
	}
	if _, err = o.Pin(".py"); err == nil {
		t.Fatal("extension mismatch after pin")
	}
	if err = os.Rename(path, alias); err == nil {
		t.Fatal("pinned image replaced")
	}
	if file, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
		file.Close()
		t.Fatal("pinned image writable")
	}
	if err = o.Close(); err != nil {
		t.Fatal(err)
	}
	if err = os.Rename(path, alias); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, append(image, 0), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err = o.Pin(".exe"); err == nil {
		t.Fatal("accepted new content after release")
	}
}
