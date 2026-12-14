package unix

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func Processes() ([]Process, error) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil, err
	}
	uid := uint32(os.Geteuid())
	var out []Process
	for _, entry := range entries {
		pid, err := strconv.Atoi(entry.Name())
		if err != nil || pid <= 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.Sys().(*syscall.Stat_t).Uid != uid {
			continue
		}
		path, err := os.Readlink("/proc/" + entry.Name() + "/exe")
		if err == nil && filepath.IsAbs(path) && !strings.HasSuffix(path, " (deleted)") {
			out = append(out, Process{pid, path})
		}
	}
	return out, nil
}

func CommandLine(pid int) string {
	file, err := os.Open("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil {
		return ""
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, 1<<20+1))
	if err != nil || len(raw) > 1<<20 {
		return ""
	}
	return commandArgs(raw)
}

func Listeners() map[int]int {
	table, err := os.Open("/proc/net/tcp")
	if err != nil {
		return nil
	}
	inodes := tcpInodes(table)
	table.Close()
	if len(inodes) == 0 {
		return nil
	}
	procs, _ := Processes()
	out := make(map[int]int)
	for _, p := range procs {
		dir := "/proc/" + strconv.Itoa(p.PID) + "/fd"
		f, err := os.Open(dir)
		if err != nil {
			continue
		}
		for {
			names, err := f.Readdirnames(128)
			for _, name := range names {
				target, err := os.Readlink(dir + "/" + name)
				if port := inodes[target]; err == nil && port != 0 {
					recordOwner(out, port, p.PID)
				}
			}
			if err != nil {
				break
			}
		}
		f.Close()
	}
	return out
}

// Browsers includes known browser names even if not installed. A missing
// Path permits explicit resolution without advertising an installation.
func Browsers() []Browser {
	var out []Browser
	for _, b := range browsers {
		entry := Browser{ID: b.id, Name: b.name}
		for _, bin := range b.binaries {
			path, err := exec.LookPath(bin)
			if err == nil && filepath.IsAbs(path) {
				// Snap and other launchers dispatch by argv[0]. Keep the symlink.
				entry.Path = path
				break
			}
		}
		out = append(out, entry)
	}
	return out
}
