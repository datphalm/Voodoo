//go:build !windows

package vdp

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"voodoo/internal/graph"
)

// Inherited stdin/stdout pipes start in blocking mode. Register fresh
// nonblocking descriptors with the Go poller so Close interrupts a read or
// write on a stalled peer. Writing through the duplicate also avoids the
// special SIGPIPE exit behavior on fd 1, which would bypass rollback.
func pollablePipe(f *os.File) (*os.File, error) {
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Mode()&(os.ModeNamedPipe|os.ModeSocket) == 0 {
		return f, nil
	}
	fd, err := syscall.Dup(int(f.Fd()))
	if err != nil {
		return nil, err
	}
	syscall.CloseOnExec(fd)
	if err := syscall.SetNonblock(fd, true); err != nil {
		syscall.Close(fd)
		return nil, err
	}
	f.Close()
	return os.NewFile(uintptr(fd), f.Name()), nil
}

func stdioStream() (*stream, error) {
	r, err := pollablePipe(os.Stdin)
	if err != nil {
		return nil, err
	}
	w, err := pollablePipe(os.Stdout)
	if err != nil {
		r.Close()
		return nil, err
	}
	return newStream(r, w), nil
}

// SocketPath also maps a logical pipe ID to a private path short enough for
// sockaddr_un.sun_path on both macOS (104 bytes) and Linux (108 bytes).
func SocketPath(name string) (string, error) {
	if filepath.IsAbs(name) {
		if filepath.Clean(name) == name && len(name) < 104 && !strings.ContainsRune(name, 0) {
			return name, nil
		}
	} else if id := strings.TrimPrefix(name, PipePrefix); graph.ValidProviderID(id) {
		dir := "/tmp/voodoo-vdp-" + strconv.Itoa(os.Geteuid())
		if len(id) > 64 {
			id = fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
		}
		return filepath.Join(dir, id+".sock"), nil
	}
	return "", errors.New("vdp: invalid Unix socket name")
}

func socketDir(path string, create bool) error {
	dir := filepath.Dir(path)
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
		return errors.New("vdp: socket directory must be private and owned by this user")
	}
	return nil
}

func DialPipe(ctx context.Context, name string, h Hello) (*Client, error) {
	if err := h.validate(); err != nil {
		return nil, err
	}
	path, err := SocketPath(name)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for delay := 5 * time.Millisecond; ; delay = min(delay*2, 100*time.Millisecond) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		err = socketDir(path, false)
		if err == nil {
			var info os.FileInfo
			if info, err = os.Lstat(path); err == nil {
				if info.Mode()&os.ModeSocket == 0 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) {
					return nil, errors.New("vdp: expected an owned local socket")
				}
				var conn net.Conn
				conn, err = (&net.Dialer{}).DialContext(ctx, "unix", path)
				if err == nil {
					return connect(ctx, newStream(conn, conn), h, nil)
				}
			}
		}
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, err
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(delay):
		}
	}
}

func ServePipe(ctx context.Context, name string, h Hello, p graph.GraphProvider, caps []Capability) (err error) {
	if p == nil {
		return errors.New("vdp: missing provider")
	}
	defer closeProvider(p, &err)
	if err := h.validate(); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	path, err := SocketPath(name)
	if err != nil {
		return err
	}
	if err := socketDir(path, true); err != nil {
		return err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return err
	}
	stop := context.AfterFunc(ctx, func() { _ = listener.Close() })
	conn, err := listener.AcceptUnix()
	stop()
	// Each endpoint admits one authenticated session. Closing the listener
	// unlinks the socket even if the connected driver subsequently crashes.
	_ = listener.Close()
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	return serve(ctx, newStream(conn, conn), h, p, caps)
}
