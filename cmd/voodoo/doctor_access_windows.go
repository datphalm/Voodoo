package main

import (
	"os"
	"syscall"
)

// Ask Windows to check the current token against the directory ACL. Opening
// an existing directory with create rights does not create a probe file.
func directoryAccess(path string, info os.FileInfo, _ bool) bool {
	p, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return false
	}
	const list, addFile, addDir, traverse, readAttributes = 1, 2, 4, 32, 128
	h, err := syscall.CreateFile(p, list|addFile|addDir|traverse|readAttributes,
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return false
	}
	f := os.NewFile(uintptr(h), path)
	defer f.Close()
	actual, err := f.Stat()
	return err == nil && os.SameFile(info, actual)
}
