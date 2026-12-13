//go:build linux || darwin

package target

import (
	"os"
	"syscall"
)

func lockRecords(f *os.File, exclusive bool) error {
	mode := syscall.LOCK_SH
	if exclusive {
		mode = syscall.LOCK_EX
	}
	return syscall.Flock(int(f.Fd()), mode)
}
