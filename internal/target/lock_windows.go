package target

import (
	"os"
	"syscall"
	"unsafe"
)

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

func lockRecords(f *os.File, exclusive bool) error {
	var flags uintptr
	if exclusive {
		flags = 2 // LOCKFILE_EXCLUSIVE_LOCK
	}
	var pos syscall.Overlapped
	if ok, _, err := lockFileEx.Call(f.Fd(), flags, 0, 1, 0, uintptr(unsafe.Pointer(&pos))); ok == 0 {
		return err
	}
	return nil
}
