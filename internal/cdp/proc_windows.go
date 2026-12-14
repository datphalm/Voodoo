//go:build windows

package cdp

import (
	"encoding/binary"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"
)

// Strictly 0x1000 (PROCESS_QUERY_LIMITED_INFORMATION); never use PROCESS_VM_READ.
const (
	processQueryLimitedInfo = 0x1000
	processInfoCmdLine      = 60
	statusInfoLengthErr     = 0xC0000004
	statusBufferTooSmall    = 0xC0000023
	statusBufferOverflow    = 0x80000005
	createNoWindow          = 0x08000000
)

var (
	sys32                          = filepath.Join(systemRoot(), "System32")
	kernel32                       = syscall.NewLazyDLL(filepath.Join(sys32, "kernel32.dll"))
	ntdll                          = syscall.NewLazyDLL(filepath.Join(sys32, "ntdll.dll"))
	iphlpapi                       = syscall.NewLazyDLL(filepath.Join(sys32, "iphlpapi.dll"))
	procQueryFullProcessImageNameW = kernel32.NewProc("QueryFullProcessImageNameW")
	procNtQueryInformationProcess  = ntdll.NewProc("NtQueryInformationProcess")
	procGetExtendedTcpTable        = iphlpapi.NewProc("GetExtendedTcpTable")
)

func privateProfileDir(st os.FileInfo) bool {
	return st.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT == 0
}

func systemRoot() string {
	if r := os.Getenv("SystemRoot"); r != "" {
		return r
	}
	return `C:\Windows`
}

type unicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

type Process struct {
	PID     int
	ExePath string
}

func Processes() ([]Process, error) {
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.CloseHandle(snap)

	var pe syscall.ProcessEntry32
	pe.Size = uint32(unsafe.Sizeof(pe))
	if err := syscall.Process32First(snap, &pe); err != nil {
		return nil, err
	}

	var procs []Process
	var pathBuf [1024]uint16
	for {
		if pe.ProcessID > 4 {
			if exe := queryExePath(pe.ProcessID, pathBuf[:]); exe != "" {
				procs = append(procs, Process{PID: int(pe.ProcessID), ExePath: exe})
			}
		}
		if syscall.Process32Next(snap, &pe) != nil {
			break
		}
	}
	return procs, nil
}

func queryExePath(pid uint32, buf []uint16) string {
	h, err := syscall.OpenProcess(processQueryLimitedInfo, false, pid)
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)

	size := uint32(len(buf))
	r1, _, _ := procQueryFullProcessImageNameW.Call(
		uintptr(h),
		0,
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&size)),
	)
	if r1 == 0 || size == 0 {
		return ""
	}
	return syscall.UTF16ToString(buf[:size])
}

func CommandLine(pid int) string {
	h, err := syscall.OpenProcess(processQueryLimitedInfo, false, uint32(pid))
	if err != nil {
		return ""
	}
	defer syscall.CloseHandle(h)

	var stackBuf [4096]byte
	buf := stackBuf[:]
	var retLen uint32
	r1, _, _ := procNtQueryInformationProcess.Call(
		uintptr(h), processInfoCmdLine, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&retLen)),
	)
	if (r1 == statusInfoLengthErr || r1 == statusBufferTooSmall || r1 == statusBufferOverflow) &&
		retLen > uint32(len(buf)) && retLen <= 65536 {
		buf = make([]byte, retLen)
		r1, _, _ = procNtQueryInformationProcess.Call(
			uintptr(h), processInfoCmdLine, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&retLen)),
		)
	}
	if r1 != 0 || len(buf) < int(unsafe.Sizeof(unicodeString{})) {
		return ""
	}

	us := (*unicodeString)(unsafe.Pointer(&buf[0]))
	if us.Length == 0 || us.Buffer == nil {
		return ""
	}
	base := uintptr(unsafe.Pointer(&buf[0]))
	ptr := uintptr(unsafe.Pointer(us.Buffer))
	if ptr < base || ptr+uintptr(us.Length) > base+uintptr(len(buf)) {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(us.Buffer, int(us.Length/2)))
}

func Listeners() map[int]int {
	const (
		afInet                 = 2
		tcpTableOwnerPIDListen = 3
		errInsufficientBuffer  = 122
		rowSize                = 24
	)
	buf := make([]byte, 8192)
	size := uint32(len(buf))
	r1, _, _ := procGetExtendedTcpTable.Call(
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDListen, 0,
	)
	if r1 == errInsufficientBuffer && size > 0 && size <= 4<<20 {
		buf = make([]byte, size)
		r1, _, _ = procGetExtendedTcpTable.Call(
			uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)), 0, afInet, tcpTableOwnerPIDListen, 0,
		)
	}
	if r1 != 0 || len(buf) < 4 {
		return nil
	}
	out := map[int]int{}
	n := int(binary.LittleEndian.Uint32(buf[:4]))
	for i := 0; i < n; i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		isLoopback := buf[off+4] == 127 && buf[off+5] == 0 && buf[off+6] == 0 && buf[off+7] == 1
		if !isLoopback {
			continue
		}
		out[int(binary.BigEndian.Uint16(buf[off+8:off+10]))] = int(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
	}
	return out
}

func configureLaunch(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func configureKeeper(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow,
		HideWindow:    true,
	}
}
