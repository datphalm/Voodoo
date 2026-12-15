package main

import (
	"debug/buildinfo"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

func localPath(path string) bool {
	return filepath.IsAbs(path) && (runtime.GOOS != "windows" ||
		len(filepath.VolumeName(path)) == 2 && !strings.Contains(path[2:], ":"))
}

func driverBinary(dir, id string, universal bool) (string, error) {
	name := "voodoo-driver-" + id
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	// A configured bundle overrides discovery for local recipes. Falling
	// through to another executable would hide a broken installation.
	configured := false
	if universal {
		if base, set := os.LookupEnv("VOODOO_DRIVER_DIR"); set {
			dir, configured = base, true
		}
		if !localPath(dir) {
			return "", os.ErrInvalid
		}
		sub := filepath.Join(dir, id)
		if info, err := os.Lstat(sub); err == nil {
			if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
				return "", os.ErrInvalid
			}
			dir, configured = sub, true
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if localPath(dir) {
		candidate := filepath.Join(dir, name)
		if _, err := os.Lstat(candidate); configured || !errors.Is(err, os.ErrNotExist) {
			return candidate, err
		}
	}
	return exec.LookPath(name)
}

// Inspect installed Go build metadata without running a discovered binary or
// copying its filesystem path, version strings or build settings into reports.
// This is an identity and platform check, not proof of provenance.
func driverCheck(dir, id string, universal bool) check {
	name := "VDP " + id
	path, err := driverBinary(dir, id, universal)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, exec.ErrNotFound) {
		fix := "Install voodoo-driver-" + id + " alongside voodoo or on PATH."
		if universal {
			fix = "Install voodoo-driver-" + id + " or check the selected VOODOO_DRIVER_DIR bundle."
		}
		return check{name, "idle", "Optional driver not found", fix}
	}
	bad := check{name, "warn", "Driver file is unavailable or invalid", "Check permissions and reinstall the matching driver for this platform."}
	if err != nil || !localPath(path) {
		return bad
	}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > 128<<20 {
		return bad
	}
	if _, err := exec.LookPath(path); err != nil {
		return bad
	}
	info, err := buildinfo.ReadFile(path)
	if err != nil {
		return bad
	}
	want := "voodoo/cmd/voodoo-driver-" + id
	if universal {
		want = "voodoo/drivers/" + id
	}
	if info.Path != want {
		bad.Detail = "Wrong Go command for this driver"
		return bad
	}
	var goos, arch string
	for _, setting := range info.Settings {
		switch setting.Key {
		case "GOOS":
			goos = setting.Value
		case "GOARCH":
			arch = setting.Value
		}
	}
	if goos != runtime.GOOS || arch != runtime.GOARCH {
		bad.Detail = "Driver build does not match this OS and architecture"
		return bad
	}
	return check{name, "ok", "Go command and platform match", ""}
}

func driverChecks(dir string) []check {
	var checks []check
	for _, id := range []string{"android", "audio", "fsclip", "sysmon"} {
		checks = append(checks, driverCheck(dir, id, false))
	}
	for _, id := range []string{"native", "gfx", "vm", "net"} {
		checks = append(checks, driverCheck(dir, id, true))
	}
	return checks
}

func fixturePlatform() check {
	return check{"Live fixtures", "unsupported", "Native, GFX, VM and Net fixtures require Windows amd64", ""}
}

func sdkTool(names ...string) bool {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && localPath(path) {
			if st, err := os.Stat(path); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
				return true
			}
		}
	}
	return false
}

func optionalFiles(name string, present bool, fix string) check {
	if present {
		return check{name, "ok", "Files found (not launched)", ""}
	}
	return check{name, "idle", "Optional files not found", fix}
}

func sdkChecks() []check {
	return []check{
		optionalFiles("SDK Go", sdkTool("go"), "Install Go 1.27 or later."),
		optionalFiles("SDK Python", sdkTool("python", "python3"), "Install Python 3 on PATH."),
		optionalFiles("SDK TypeScript", sdkTool("node"), "Install Node.js 24 or later."),
		optionalFiles("SDK Rust", sdkTool("cargo") && sdkTool("rustc"), "Install Cargo and rustc."),
		optionalFiles("SDK C++", sdkTool("g++", "clang++", "c++"), "Install a C++20 compiler on PATH."),
	}
}
