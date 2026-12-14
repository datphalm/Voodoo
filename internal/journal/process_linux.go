//go:build linux

package journal

import (
	"bytes"
	"errors"
	"os"
	"strconv"
	"strings"
)

func processIdentity(p *os.Process, checkParent bool) (string, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(p.Pid) + "/stat")
	if errors.Is(err, os.ErrNotExist) {
		return "", os.ErrProcessDone
	}
	if err != nil {
		return "", err
	}
	// The comm field can contain spaces and closing parentheses. Field 22
	// measures ticks since boot, so it is unique only within one boot.
	end := bytes.LastIndexByte(data, ')')
	fields := strings.Fields(string(data[end+1:]))
	if end < 0 || len(fields) < 20 {
		return "", errors.New("journal: malformed process stat")
	}
	if fields[0] == "Z" || fields[0] == "X" {
		return "", os.ErrProcessDone
	}
	if checkParent && fields[1] != strconv.Itoa(os.Getpid()) {
		return "", errors.New("journal: process is not an owned child")
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(boot)) + ":" + fields[19], nil
}
