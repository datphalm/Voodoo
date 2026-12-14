//go:build darwin || linux

package unix

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestOwnProcessAndListener(t *testing.T) {
	procs, err := Processes()
	if err != nil || !slices.ContainsFunc(procs, func(p Process) bool { return p.PID == os.Getpid() && filepath.IsAbs(p.ExePath) }) {
		t.Fatalf("missing self: %v", err)
	}
	if CommandLine(os.Getpid()) == "" || CommandLine(-1) != "" {
		t.Fatal("incorrect process arguments")
	}
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	if pid := Listeners()[port]; pid != os.Getpid() {
		t.Fatalf("owner of loopback port %d = %d, want %d", port, pid, os.Getpid())
	}
}

func TestInstallLayouts(t *testing.T) {
	for _, name := range []string{"Obsidian", "Obsidian.app", "MacOS", "Discord"} {
		root := filepath.Join(t.TempDir(), name)
		exe, res := filepath.Join(root, "obsidian"), filepath.Join(root, "resources")
		if name == "Obsidian.app" || name == "MacOS" {
			bundle := root
			if name == "MacOS" {
				bundle = filepath.Join(root, "Obsidian.app")
			}
			exe = filepath.Join(bundle, "Contents", "MacOS", "Obsidian")
			res = filepath.Join(bundle, "Contents", "Resources")
			if name == "MacOS" {
				root = filepath.Dir(exe)
			}
		}
		if name == "Discord" {
			exe = filepath.Join(root, "CustomName")
		}
		if _, _, ok := ElectronLayout(root, ""); ok {
			t.Fatal("accepted missing layout")
		}
		for _, dir := range []string{res, filepath.Dir(exe)} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(res, "app.asar"), []byte("app"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(filepath.Dir(exe), "chrome-sandbox"), []byte("helper"), 0700); err != nil {
			t.Fatal(err)
		}
		if _, _, ok := ElectronLayout(root, ""); ok {
			t.Fatal("selected a helper")
		}
		if err := os.WriteFile(exe, []byte("app"), 0700); err != nil {
			t.Fatal(err)
		}
		for _, hint := range []string{"", exe} {
			if got, resources, ok := ElectronLayout(root, hint); !ok || got != exe || res != resources {
				t.Fatal(got, resources, ok)
			}
		}
	}
}
