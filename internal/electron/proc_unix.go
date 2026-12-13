//go:build darwin || linux

package electron

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"voodoo/internal/target"
)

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
	if runtime.GOOS != "linux" {
		return nil, nil
	}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	var procs []osProc
	for _, ent := range entries {
		pid, err := strconv.Atoi(ent.Name())
		if err != nil || pid <= 0 {
			continue
		}
		if exe, err := os.Readlink(filepath.Join("/proc", ent.Name(), "exe")); err == nil && exe != "" {
			procs = append(procs, osProc{PID: pid, ExePath: exe})
		}
	}
	return procs, nil
}

func queryProcessCmdLine(pid int) string {
	if runtime.GOOS != "linux" {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "cmdline"))
	if err != nil {
		return ""
	}
	return strings.ReplaceAll(string(raw), "\x00", " ")
}

func discoverInstallCandidates() []installHint {
	var roots []string
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		roots = []string{"/Applications", filepath.Join(home, "Applications")}
	} else {
		roots = []string{"/opt", "/usr/lib", filepath.Join(home, ".local", "share")}
	}
	var hints []installHint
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

func resolveUserDataDir(pkgNames ...string) string {
	cfg, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	for _, name := range pkgNames {
		if name != "" {
			return filepath.Join(cfg, name)
		}
	}
	return ""
}

func isolatedEnv(appID, profileDir string) []string {
	var env []string
	if runtime.GOOS == "linux" {
		env = append(env, "XDG_CONFIG_HOME="+profileDir)
	}
	if strings.EqualFold(appID, "discord") {
		env = append(env, "DISCORD_USER_DATA_DIR="+profileDir)
	}
	return env
}

func listeningPIDOnPort(port int) int { return 0 }

func spawnDetached(exe string, args, extraEnv []string) (int, <-chan error, error) {
	cmd := exec.Command(exe, args...)
	cmd.Dir = filepath.Dir(exe)
	if len(extraEnv) > 0 {
		cmd.Env = mergeEnv(os.Environ(), extraEnv)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, nil, err
	}
	exitCh := make(chan error, 1)
	go func() {
		exitCh <- cmd.Wait()
	}()
	return cmd.Process.Pid, exitCh, nil
}

func spawnHiddenHelper(exe string, args []string) (int, error) {
	cmd := exec.Command(exe, args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

func terminateAppProcs(procs []target.ProcInfo, gracefulTimeout time.Duration) error {
	for _, p := range procs {
		if p.IsMain {
			_ = syscall.Kill(p.PID, syscall.SIGTERM)
		}
	}
	deadline := time.Now().Add(gracefulTimeout)
	for time.Now().Before(deadline) {
		if !anyAlive(procs) {
			return nil
		}
		time.Sleep(80 * time.Millisecond)
	}
	for _, p := range procs {
		_ = syscall.Kill(p.PID, syscall.SIGKILL)
	}
	return nil
}

func anyAlive(procs []target.ProcInfo) bool {
	for _, p := range procs {
		if syscall.Kill(p.PID, 0) == nil {
			return true
		}
	}
	return false
}
