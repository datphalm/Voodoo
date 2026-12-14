package journal

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func parseDarwinPS(raw string, checkParent bool, selfPID int) (string, error) {
	var line string
	for part := range strings.SplitSeq(raw, "\n") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			line = trimmed
			break
		}
	}
	if line == "" {
		return "", os.ErrProcessDone
	}
	fields := strings.Fields(line)
	if len(fields) < 3 {
		return "", errors.New("journal: invalid ps output")
	}
	ppid, err := strconv.Atoi(fields[0])
	if err != nil || ppid < 0 {
		return "", errors.New("journal: invalid ps ppid")
	}
	if strings.ContainsRune(fields[1], 'Z') {
		return "", os.ErrProcessDone
	}
	if checkParent && ppid != selfPID {
		return "", errors.New("journal: process is not an owned child")
	}
	return fmt.Sprintf("%d:%s", ppid, strings.Join(fields[2:], " ")), nil
}
