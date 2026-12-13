//go:build windows

package electron

import (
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

type installHint struct {
	Name string
	Dir  string
	Exe  string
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
		h, err := syscall.OpenProcess(0x1000, false, uint32(pid))
		if err != nil {
			continue
		}
		var code uint32
		err = syscall.GetExitCodeProcess(h, &code)
		_ = syscall.CloseHandle(h)
		if err == nil && code == 259 {
			alive = append(alive, pid)
		}
	}
	return alive
}
