package target

import (
	"os"
	"syscall"
)

func isReparsePoint(info os.FileInfo) bool {
	return info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}
