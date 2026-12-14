//go:build !windows

package pkgmgr

import (
	"context"
	"fmt"
	"os"
	"syscall"
)

func identity(dir string) (string, error) {
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	s := st.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%x:%x", s.Dev, s.Ino), nil
}

func movePackage(_ context.Context, from, to string, _ Receipt) error {
	return os.Rename(from, to)
}
