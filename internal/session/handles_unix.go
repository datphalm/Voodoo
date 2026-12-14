//go:build darwin || linux

package session

import "os"

var portalPainter func(uintptr, int32, int32, string)

func windowPID(uintptr) uint32 { return 0 }

func handleCount() int {
	files, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		files, _ = os.ReadDir("/dev/fd")
	}
	return max(0, len(files)-1)
}
