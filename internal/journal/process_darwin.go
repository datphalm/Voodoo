//go:build darwin

package journal

import (
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

func processIdentity(p *os.Process, checkParent bool) (string, error) {
	// Darwin's 64-bit kinfo_proc starts with extern_proc.p_starttime.
	// Query one PID only via CTL_KERN, KERN_PROC, KERN_PROC_PID.
	mib := [4]int32{1, 14, 1, int32(p.Pid)}
	var data [648]byte
	n := uintptr(len(data))
	_, _, err := syscall.Syscall6(syscall.SYS___SYSCTL, uintptr(unsafe.Pointer(&mib[0])), uintptr(len(mib)), uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(&n)), 0, 0)
	if err != 0 {
		return "", err
	}
	if n == 0 || data[36] == 5 {
		return "", os.ErrProcessDone
	}
	if n != uintptr(len(data)) || int(binary.LittleEndian.Uint32(data[40:])) != p.Pid {
		return "", errors.New("journal: invalid kinfo_proc")
	}
	if checkParent && int(binary.LittleEndian.Uint32(data[560:])) != os.Getpid() {
		return "", errors.New("journal: process is not an owned child")
	}
	return fmt.Sprintf("%x", data[:12]), nil
}
