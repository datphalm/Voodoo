//go:build !windows

package journal

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestUnixSocketRecovery(t *testing.T) {
	ctx := t.Context()
	dir, err := os.MkdirTemp("/tmp", "vwal-")
	if err != nil {
		dir, err = os.MkdirTemp("", "vwal-")
	}
	must(t, err)
	defer os.RemoveAll(dir)
	if resolved, err := filepath.EvalSymlinks(dir); err == nil {
		dir = resolved
	}
	s := WALStore{Dir: dir}
	path := filepath.Join(dir, "vdp.sock")
	socket, err := net.ListenUnix("unix", &net.UnixAddr{Net: "unix", Name: path})
	must(t, err)
	socket.SetUnlinkOnClose(false)
	defer socket.Close()
	id, err := s.TrackFile(ctx, "socket", path)
	must(t, err)
	must(t, socket.Close())
	report, err := s.Recover(ctx)
	must(t, err)
	if !slices.Equal(report.Recovered, []string{id}) {
		t.Fatal(report)
	}
	if _, err = os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("socket still present", err)
	}
}
