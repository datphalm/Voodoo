//go:build windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

// The sidecar can use an isolated LOCALAPPDATA for its private journal.
// Resolve the per-user interpreter from Windows, never from that writable
// profile, the package directory or PATH.
func python314() (string, error) {
	root := os.Getenv("SystemRoot")
	if !filepath.IsAbs(root) {
		return "", errors.New("missing Windows system root")
	}
	getFolder := syscall.NewLazyDLL(filepath.Join(root, "System32", "shell32.dll")).NewProc("SHGetFolderPathW")
	if err := getFolder.Find(); err != nil {
		return "", err
	}
	const csidlLocalAppData = 0x001c
	var path [syscall.MAX_PATH]uint16
	hr, _, _ := getFolder.Call(0, csidlLocalAppData, 0, 0, uintptr(unsafe.Pointer(&path[0])))
	dir := syscall.UTF16ToString(path[:])
	if hr != 0 || !filepath.IsAbs(dir) {
		return "", errors.New("cannot resolve the local Python 3.14 installation directory")
	}
	return filepath.Join(dir, "Programs", "Python", "Python314", "python.exe"), nil
}
