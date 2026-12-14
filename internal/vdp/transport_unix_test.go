//go:build !windows

package vdp

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voodoo/internal/graph"
)

func assertPipeGone(t *testing.T, name string) {
	t.Helper()
	path, err := SocketPath(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("socket left behind: %v", err)
	}
}

func TestSocketOwnership(t *testing.T) {
	h, err := NewSession()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("/tmp", "vdp-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "session")
	for _, bad := range []string{"", ".", "..", "../other", "./session", dir + "/../other", "/x" + strings.Repeat("a", 102), "/tmp/bad\x00path"} {
		if _, err := SocketPath(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	for _, name := range []string{h.Session, strings.Repeat("a", 128)} {
		logical, err := SocketPath(name)
		alias, aliasErr := SocketPath(PipePrefix + name)
		if err != nil || aliasErr != nil || !filepath.IsAbs(logical) || logical != alias || len(logical) >= 104 {
			t.Fatalf("logical ID %q: %q %v %v", name, logical, err, aliasErr)
		}
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := ServePipe(t.Context(), path, h, graph.NewRegistry(nil), nil); err == nil {
		t.Fatal("public parent")
	}
	if _, err := DialPipe(t.Context(), path, h); err == nil {
		t.Fatal("dialed public parent")
	}
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := DialPipe(t.Context(), path, h); err == nil {
		t.Fatal("accepted regular file")
	}
	if err := ServePipe(t.Context(), path, h, graph.NewRegistry(nil), nil); err == nil {
		t.Fatal("overwrote regular file")
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "original" {
		t.Fatal("file changed")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	if err := ServePipe(t.Context(), path, h, graph.NewRegistry(nil), nil); err == nil {
		t.Fatal("replaced a live socket")
	}
	link := path + ".link"
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, err := DialPipe(t.Context(), link, h); err == nil {
		t.Fatal("followed a socket symlink")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := DialPipe(ctx, path+".missing", h); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}
