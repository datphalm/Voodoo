//go:build windows && amd64

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

// Compile before moving into the Unicode directory. The Windows JDK 17
// launcher itself cannot represent every directory name on its command line.
func counterTarget(t *testing.T, backend string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join("..", "..", "examples", "drivers", "targets")
	name := "counter.py"
	if backend == "jvm" {
		name = "Counter.class"
		build := exec.CommandContext(t.Context(), filepath.Join(os.Getenv("JAVA_HOME"), "bin", "javac.exe"),
			"-proc:none", "--release", "17", "-d", dir, filepath.Join(source, "Counter.java"))
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("compile plain Java target: %v %s", err, out)
		}
		source = dir
	}
	data, err := os.ReadFile(filepath.Join(source, name))
	if err != nil {
		t.Fatal(err)
	}
	targetDir := filepath.Join(dir, "counter 猫 #1 %")
	if err := os.Mkdir(targetDir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(targetDir, name)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path, fmt.Sprintf("%x", sha256.Sum256(data))
}

func TestApprovedCounter(t *testing.T) {
	for _, backend := range []string{"jvm", "python"} {
		t.Run(backend, func(t *testing.T) {
			exe := buildVMTest(t, backend)
			path, digest := counterTarget(t, backend)
			args := []string{"-backend", backend, "-launch", path, "-allow-sha256", fmt.Sprintf("%064d", 0)}
			unapproved, err := vdp.Start(t.Context(), exe, args...)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = unapproved.Close() })
			if _, err := unapproved.Query(t.Context(), graph.Selector{}); err == nil {
				t.Fatal("unapproved counter target started")
			}
			if err := unapproved.Close(); err != nil {
				t.Fatal(err)
			}
			s := startVMTest(t, exe, backend, "-launch", path, "-allow-sha256", digest)
			before := s.evidence()
			if before["launch"] != true {
				t.Fatalf("missing launch evidence: %v", before)
			}
			s.expect("root", "level", "7")
			s.expect("player", "score", "107")
			if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
				f.Close()
				t.Fatal("approved target was writable during session")
			} else if !errors.Is(err, syscall.Errno(32)) { // ERROR_SHARING_VIOLATION
				t.Fatal(err)
			}
			a := s.set("root", "level", "14")
			b := s.set("player", "score", "-123")
			for range 3 {
				s.gc()
			}
			s.checkGC(before, s.evidence())
			s.undo(b)
			s.undo(a)
			s.expect("player", "score", "107")
			s.expect("root", "level", "7")
			s.close()
			data, err := os.ReadFile(path)
			if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != digest {
				t.Fatalf("external target changed: %v", err)
			}
			if files, err := os.ReadDir(filepath.Dir(path)); err != nil || len(files) != 1 {
				t.Fatalf("external target directory changed: %v, %v", files, err)
			}
			if err := os.Rename(path, path+".released"); err != nil {
				t.Fatalf("target still pinned after session: %v", err)
			}
		})
	}
}
