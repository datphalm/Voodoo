//go:build darwin || linux

package cdp

import (
	"os"
	"os/exec"
	"syscall"

	"voodoo/internal/platform/unix"
)

type Process = unix.Process

func privateProfileDir(st os.FileInfo) bool {
	return st.Mode().Perm()&0022 == 0 && st.Sys().(*syscall.Stat_t).Uid == uint32(os.Geteuid())
}

func Processes() ([]Process, error) { return unix.Processes() }
func CommandLine(pid int) string    { return unix.CommandLine(pid) }
func Listeners() map[int]int        { return unix.Listeners() }

func configureLaunch(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func configureKeeper(cmd *exec.Cmd) { configureLaunch(cmd) }
