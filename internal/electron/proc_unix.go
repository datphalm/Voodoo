//go:build darwin || linux

package electron

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"voodoo/internal/platform/unix"
	"voodoo/internal/target"
)

type installHint struct {
	Name string
	Dir  string
	Exe  string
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

func resolveSingleRoot(root string, hint installHint) (resolvedLayout, bool) {
	exe, res, ok := unix.ElectronLayout(root, hint.Exe)
	return resolvedLayout{RootDir: root, ExePath: exe, ResDir: res, Hint: hint}, ok
}

func resourcesPath(dir string) string {
	if runtime.GOOS == "darwin" {
		return filepath.Join(dir, "..", "Resources")
	}
	return filepath.Join(dir, "resources")
}
