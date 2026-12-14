//go:build windows

package sysmon

import (
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"unsafe"
)

var (
	kernel     = syscall.NewLazyDLL("kernel32.dll")
	imageName  = kernel.NewProc("QueryFullProcessImageNameW")
	memoryInfo = kernel.NewProc("K32GetProcessMemoryInfo")
	user       = syscall.NewLazyDLL("user32.dll")
	foreground = user.NewProc("GetForegroundWindow")
	windowPID  = user.NewProc("GetWindowThreadProcessId")
	tcpTable   = syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "iphlpapi.dll")).NewProc("GetExtendedTcpTable")
)

type sample struct {
	workingSet  uintptr
	focused     bool
	connections int
}

type process struct {
	handle syscall.Handle
	pid    uint32
	name   string
	table  []byte
}

func openProcess(pid uint32) (process, error) {
	const queryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(queryLimitedInformation|syscall.SYNCHRONIZE, false, pid)
	if err != nil {
		return process{}, err
	}
	for size := uint32(512); ; size = 32768 {
		path := make([]uint16, size)
		n := size
		ok, _, err := imageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&n)))
		if ok != 0 {
			return process{handle: h, pid: pid, name: filepath.Base(syscall.UTF16ToString(path[:n])), table: make([]byte, 8192)}, nil
		}
		if err != syscall.ERROR_INSUFFICIENT_BUFFER || size == 32768 {
			syscall.CloseHandle(h)
			return process{}, err
		}
	}
}

func (p *process) sample() (sample, error) {
	// Keep the original handle pinned and reject exited targets, even if the
	// numeric PID has since been reused by another process.
	status, err := syscall.WaitForSingleObject(p.handle, 0)
	if err != nil {
		return sample{}, err
	}
	if status != syscall.WAIT_TIMEOUT {
		return sample{}, os.ErrProcessDone
	}
	var counters struct {
		size, pageFaults           uint32
		peakWorkingSet, workingSet uintptr
		quotasAndPagefile          [6]uintptr
	}
	counters.size = uint32(unsafe.Sizeof(counters))
	if ok, _, err := memoryInfo.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&counters)), uintptr(counters.size)); ok == 0 {
		return sample{}, err
	}
	s := sample{workingSet: counters.workingSet}
	if hwnd, _, _ := foreground.Call(); hwnd != 0 {
		var pid uint32
		windowPID.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
		s.focused = pid == p.pid
	}
	for _, family := range []uintptr{syscall.AF_INET, syscall.AF_INET6} {
		count, err := p.connections(family)
		if err != nil {
			return sample{}, err
		}
		s.connections += count
	}
	return s, nil
}

func (p *process) connections(family uintptr) (int, error) {
	const ownerPIDConnections = 4
	for range 4 {
		n := uint32(len(p.table))
		rc, _, _ := tcpTable.Call(uintptr(unsafe.Pointer(&p.table[0])), uintptr(unsafe.Pointer(&n)), 0, family, ownerPIDConnections, 0)
		if rc == 0 {
			if n > uint32(len(p.table)) {
				break
			}
			return countEstablished(p.table[:n], family, p.pid)
		}
		if rc != uintptr(syscall.ERROR_INSUFFICIENT_BUFFER) {
			return 0, syscall.Errno(rc)
		}
		if n > 32<<20 || n <= uint32(len(p.table)) {
			break
		}
		p.table = make([]byte, min(n+4096, 32<<20))
	}
	return 0, errors.New("sysmon: TCP table exceeded sampling limits")
}

func countEstablished(table []byte, family uintptr, pid uint32) (int, error) {
	// MIB_TCPROW_OWNER_PID starts with state; MIB_TCP6ROW_OWNER_PID puts it
	// after the addresses. Both rows end with the owning PID.
	stride, state := 24, 0
	if family == syscall.AF_INET6 {
		stride, state = 56, 48
	}
	word := binary.LittleEndian.Uint32
	if len(table) < 4 || word(table) > uint32((len(table)-4)/stride) {
		return 0, errors.New("sysmon: truncated TCP table")
	}
	count := 0
	for row := range int(word(table)) {
		off := 4 + row*stride
		if word(table[off+stride-4:]) == pid && word(table[off+state:]) == 5 {
			count++
		}
	}
	return count, nil
}
