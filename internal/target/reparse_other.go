//go:build !windows

package target

import "os"

func isReparsePoint(os.FileInfo) bool { return false }
