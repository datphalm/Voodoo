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

func Browsers() []Browser {
	home, _ := os.UserHomeDir()
	var out []Browser
	for _, b := range browsers {
		for _, dir := range []string{"/Applications", filepath.Join(home, "Applications")} {
			path := filepath.Join(dir, b.name+".app", "Contents", "MacOS", b.name)
			if executable(path) {
				out = append(out, Browser{b.id, b.name, path})
				break
			}
		}
	}
	return out
}
