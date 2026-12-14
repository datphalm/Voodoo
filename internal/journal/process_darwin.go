//go:build darwin

package journal

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"time"
)

func processIdentity(p *os.Process, checkParent bool) (string, error) {
	if p == nil || p.Pid <= 0 {
		return "", os.ErrProcessDone
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-ww", "-o", "ppid=,stat=,lstart=", "-p", strconv.Itoa(p.Pid))
	cmd.Env = []string{"LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && len(bytes.TrimSpace(out)) == 0 {
			return "", os.ErrProcessDone
		}
		return "", err
	}
	return parseDarwinPS(string(out), checkParent, os.Getpid())
}
