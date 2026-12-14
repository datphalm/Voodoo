package unix

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"
)

func command(path string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, path, args...).Output()
}

func Processes() ([]Process, error) {
	data, err := command("/bin/ps", "-ww", "-x", "-U", strconv.Itoa(os.Geteuid()), "-o", "pid=,comm=")
	return parsePS(data), err
}

func CommandLine(pid int) string {
	if pid <= 0 {
		return ""
	}
	data, err := command("/bin/ps", "-ww", "-p", strconv.Itoa(pid), "-o", "command=")
	if err != nil {
		return ""
	}
	return psCommandLine(data)
}

func Listeners() map[int]int {
	data, _ := command("/usr/sbin/lsof", "-nP", "-a", "-u", strconv.Itoa(os.Geteuid()), "-i4TCP", "-sTCP:LISTEN", "-Fpn")
	return parseLsof(data)
}

// Browsers includes known browser names even if not installed. A missing
// Path permits explicit resolution without advertising an installation.
func Browsers() []Browser {
	dirs := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil && filepath.IsAbs(home) {
		dirs = append(dirs, filepath.Join(home, "Applications"))
	}
	var out []Browser
	for _, b := range browsers {
		entry := Browser{ID: b.id, Name: b.name}
		for _, dir := range dirs {
			path := filepath.Join(dir, b.name+".app", "Contents", "MacOS", b.name)
			if executable(path) {
				entry.Path = path
				break
			}
		}
		out = append(out, entry)
	}
	return out
}
