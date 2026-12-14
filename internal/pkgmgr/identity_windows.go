package pkgmgr

import (
	"context"
	"errors"
	"fmt"
	"os"
	"syscall"
	"time"
	"unsafe"
)

func identity(dir string) (string, error) {
	f, err := os.Open(dir)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return directoryID(syscall.Handle(f.Fd()))
}

func directoryID(h syscall.Handle) (string, error) {
	var info syscall.ByHandleFileInformation
	if err := syscall.GetFileInformationByHandle(h, &info); err != nil {
		return "", err
	}
	if info.FileAttributes&(syscall.FILE_ATTRIBUTE_DIRECTORY|syscall.FILE_ATTRIBUTE_REPARSE_POINT) != syscall.FILE_ATTRIBUTE_DIRECTORY {
		return "", ErrChanged
	}
	return fmt.Sprintf("%x:%x:%x:%x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.Nanoseconds()), nil
}

var setFileInfo = syscall.NewLazyDLL("kernel32.dll").NewProc("SetFileInformationByHandle")

// Readers without FILE_SHARE_DELETE can block either opening the directory
// for DELETE or moving it while a child is open. Retry only those failures.
func moveForUndo(ctx context.Context, from, to string, r Receipt) error {
	const sharingViolation = syscall.Errno(32)
	for delay := 10 * time.Millisecond; ; delay *= 2 {
		err := renameDirectory(ctx, from, to, r.Identity)
		if err == nil {
			return nil
		}
		if delay > 80*time.Millisecond || (!errors.Is(err, syscall.ERROR_ACCESS_DENIED) && !errors.Is(err, sharingViolation)) {
			return &os.LinkError{Op: "rename", Old: from, New: to, Err: err}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		if _, err := os.Lstat(to); !errors.Is(err, os.ErrNotExist) {
			return errors.Join(ErrChanged, err)
		}
		st, err := os.Lstat(from)
		if err != nil || !st.IsDir() {
			return errors.Join(ErrChanged, err)
		}
		id, err := identity(from)
		if err != nil || id != r.Identity {
			return errors.Join(ErrChanged, err)
		}
		if err := verifyForUndo(ctx, from, r); err != nil {
			return err
		}
	}
}

// Rename through the handle we checked, without replacing an existing
// destination. A path-only retry could move a newly installed replacement.
func renameDirectory(ctx context.Context, from, to, expected string) error {
	const deleteAccess = 0x10000
	const fileReadAttributes = 0x80
	// Undo has already validated both names as clean absolute local paths.
	// Use the extended path prefix for installations beyond MAX_PATH.
	path, err := syscall.UTF16PtrFromString("\\\\?\\" + from)
	if err != nil {
		return err
	}
	h, err := syscall.CreateFile(path, deleteAccess|fileReadAttributes,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING,
		syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	id, err := directoryID(h)
	if err != nil || id != expected {
		return errors.Join(ErrChanged, err)
	}
	name, err := syscall.UTF16FromString("\\\\?\\" + to)
	if err != nil {
		return err
	}
	// FILE_RENAME_INFO takes its name length in bytes excluding the NUL.
	var info struct {
		replace uint32
		root    syscall.Handle
		length  uint32
		name    [32768]uint16
	}
	if len(name) > len(info.name) {
		return syscall.ENAMETOOLONG
	}
	info.length = uint32(len(name)-1) * 2
	copy(info.name[:], name)
	if err := ctx.Err(); err != nil {
		return err
	}
	const fileRenameInfo = 3
	size := unsafe.Offsetof(info.name) + uintptr(len(name))*2
	ok, _, err := setFileInfo.Call(uintptr(h), fileRenameInfo, uintptr(unsafe.Pointer(&info)), size)
	if ok == 0 {
		return err
	}
	return nil
}
