//go:build darwin || linux

package main

import (
	"os"
	"syscall"
)

func directoryAccess(path string, info os.FileInfo, private bool) bool {
	if private && (info.Mode().Perm() != 0700 || info.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid())) {
		return false
	}
	return syscall.Access(path, 7) == nil
}
