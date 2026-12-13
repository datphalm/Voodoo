//go:build windows

package electron

import (
	"encoding/binary"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"voodoo/internal/target"
)

// Strictly 0x1000 (PROCESS_QUERY_LIMITED_INFORMATION); never use PROCESS_VM_READ.
const (
	processQueryLimitedInfo = 0x1000
	processInfoCmdLine      = 60
	statusStillActive       = 259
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

type osProc struct {
	PID     int
	ExePath string
}

type installHint struct {
	Name string
	Dir  string
	Exe  string
}

func listOSProcesses() ([]osProc, error) {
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

	var procs []osProc
	var pathBuf [1024]uint16
	for {
		if pe.ProcessID > 4 {
			if exe := queryExePath(pe.ProcessID, pathBuf[:]); exe != "" {
				procs = append(procs, osProc{PID: int(pe.ProcessID), ExePath: exe})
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

func queryProcessCmdLine(pid int) string {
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

func discoverInstallCandidates() []installHint {
	var hints []installHint
	for _, hive := range []struct {
		root syscall.Handle
		path string
	}{
		{syscall.HKEY_CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Uninstall`},
		{syscall.HKEY_LOCAL_MACHINE, `Software\Microsoft\Windows\CurrentVersion\Uninstall`},
		{syscall.HKEY_LOCAL_MACHINE, `Software\WOW6432Node\Microsoft\Windows\CurrentVersion\Uninstall`},
	} {
		hints = append(hints, readUninstallHive(hive.root, hive.path)...)
	}

	var roots []string
	if local := os.Getenv("LOCALAPPDATA"); local != "" {
		roots = append(roots, local, filepath.Join(local, "Programs"), filepath.Join(local, "Google"))
	}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)"} {
		if dir := os.Getenv(env); dir != "" {
			roots = append(roots, dir)
		}
	}
	for _, root := range roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				hints = append(hints, installHint{Name: ent.Name(), Dir: filepath.Join(root, ent.Name())})
			}
		}
	}
	return hints
}

func readUninstallHive(root syscall.Handle, subkey string) []installHint {
	subUTF16, err := syscall.UTF16PtrFromString(subkey)
	if err != nil {
		return nil
	}
	var hKey syscall.Handle
	if syscall.RegOpenKeyEx(root, subUTF16, 0, syscall.KEY_READ, &hKey) != nil {
		return nil
	}
	defer syscall.CloseHandle(hKey)

	var hints []installHint
	var nameBuf [256]uint16
	for i := uint32(0); ; i++ {
		nameLen := uint32(len(nameBuf))
		if syscall.RegEnumKeyEx(hKey, i, &nameBuf[0], &nameLen, nil, nil, nil, nil) != nil {
			break
		}
		var sub syscall.Handle
		if syscall.RegOpenKeyEx(hKey, &nameBuf[0], 0, syscall.KEY_READ, &sub) != nil {
			continue
		}
		dispName := regQueryString(sub, "DisplayName")
		loc := strings.TrimRight(strings.Trim(strings.TrimSpace(regQueryString(sub, "InstallLocation")), `"`), `\`)
		iconExe := cleanIconExePath(regQueryString(sub, "DisplayIcon"))
		_ = syscall.CloseHandle(sub)

		if loc == "" && iconExe == "" {
			continue
		}
		if loc == "" {
			loc = filepath.Dir(iconExe)
		}
		hints = append(hints, installHint{Name: dispName, Dir: loc, Exe: iconExe})
	}
	return hints
}

func regQueryString(h syscall.Handle, valueName string) string {
	namePtr, err := syscall.UTF16PtrFromString(valueName)
	if err != nil {
		return ""
	}
	var typ uint32
	var buf [1024]uint16
	size := uint32(len(buf) * 2)
	if syscall.RegQueryValueEx(h, namePtr, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &size) != nil {
		return ""
	}
	if (typ != syscall.REG_SZ && typ != syscall.REG_EXPAND_SZ) || size < 2 {
		return ""
	}
	return syscall.UTF16ToString(buf[:min(int(size/2), len(buf))])
}

func cleanIconExePath(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, `"`) {
		if end := strings.IndexByte(s[1:], '"'); end >= 0 {
			s = s[1 : 1+end]
		}
	} else if idx := strings.LastIndexByte(s, ','); idx >= 0 {
		s = s[:idx]
	}
	s = strings.TrimSpace(s)
	if strings.HasSuffix(strings.ToLower(s), ".exe") {
		return s
	}
	return ""
}

func resolveUserDataDir(pkgNames ...string) string {
	roaming := os.Getenv("APPDATA")
	if roaming == "" {
		return ""
	}
	for _, name := range pkgNames {
		if name == "" {
			continue
		}
		cand := filepath.Join(roaming, name)
		if st, err := os.Stat(cand); err == nil && st.IsDir() {
			return cand
		}
	}
	if len(pkgNames) > 0 && pkgNames[0] != "" {
		return filepath.Join(roaming, pkgNames[0])
	}
	return ""
}

func isolatedEnv(appID, profileDir string) []string {
	env := []string{"APPDATA=" + profileDir}
	if strings.EqualFold(appID, "discord") {
		env = append(env, "DISCORD_USER_DATA_DIR="+profileDir)
	}
	return env
}

func listeningPIDOnPort(port int) int {
	const (
		afInet                 = 2
		tcpTableOwnerPIDListen = 3
		errInsufficientBuffer  = 122
		rowSize                = 24
	)
	if port <= 0 || port > 65535 {
		return 0
	}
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
		return 0
	}
	n := int(binary.LittleEndian.Uint32(buf[:4]))
	for i := 0; i < n; i++ {
		off := 4 + i*rowSize
		if off+rowSize > len(buf) {
			break
		}
		isLoopback := buf[off+4] == 127 && buf[off+5] == 0 && buf[off+6] == 0 && buf[off+7] == 1
		isAny := buf[off+4] == 0 && buf[off+5] == 0 && buf[off+6] == 0 && buf[off+7] == 0
		if !isLoopback && !isAny {
			continue
		}
		if int(binary.BigEndian.Uint16(buf[off+8:off+10])) == port {
			return int(binary.LittleEndian.Uint32(buf[off+20 : off+24]))
		}
	}
	return 0
}

func spawnDetached(exe string, args, extraEnv []string) (int, <-chan error, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	// Keep stdio detached so parent terminal pipes never block on long-lived GUI children.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	exitCh := make(chan error, 1)
	go func() { exitCh <- cmd.Wait() }()
	return cmd.Process.Pid, exitCh, nil
}

func spawnHiddenHelper(exe string, args []string) (int, error) {
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP | createNoWindow,
		HideWindow:    true,
	}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func terminateAppProcs(procs []target.ProcInfo, gracefulTimeout time.Duration) error {
	if len(procs) == 0 {
		return nil
	}
	pids := make([]int, 0, len(procs))
	for _, p := range procs {
		pids = append(pids, p.PID)
		if p.IsMain {
			cmd := exec.Command("taskkill", "/PID", strconv.Itoa(p.PID))
			cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
			_ = cmd.Run()
		}
	}

	var alive []int
	for deadline := time.Now().Add(gracefulTimeout); time.Now().Before(deadline); {
		alive = livingPIDs(pids)
		if len(alive) == 0 {
			return nil
		}
		time.Sleep(80 * time.Millisecond)
	}

	for _, pid := range alive {
		h, err := syscall.OpenProcess(syscall.PROCESS_TERMINATE, false, uint32(pid))
		if err != nil {
			continue
		}
		_ = syscall.TerminateProcess(h, 0)
		_ = syscall.CloseHandle(h)
	}

	for deadline := time.Now().Add(1500 * time.Millisecond); time.Now().Before(deadline); {
		alive = livingPIDs(alive)
		if len(alive) == 0 {
			return nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	if rem := livingPIDs(alive); len(rem) > 0 {
		return fmt.Errorf("processes did not exit cleanly: %v", rem)
	}
	return nil
}

func livingPIDs(pids []int) []int {
	var alive []int
	for _, pid := range pids {
		h, err := syscall.OpenProcess(processQueryLimitedInfo, false, uint32(pid))
		if err != nil {
			continue
		}
		var code uint32
		err = syscall.GetExitCodeProcess(h, &code)
		_ = syscall.CloseHandle(h)
		if err == nil && code == statusStillActive {
			alive = append(alive, pid)
		}
	}
	return alive
}
