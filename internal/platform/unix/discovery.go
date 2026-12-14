package unix

import (
	"bufio"
	"bytes"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type Process struct {
	PID     int
	ExePath string
}

type Browser struct {
	ID, Name, Path string
}

var browsers = []struct {
	id, name string
	binaries []string
}{
	{"chrome", "Google Chrome", []string{"google-chrome-stable", "google-chrome", "chrome"}},
	{"chromium", "Chromium", []string{"chromium", "chromium-browser"}},
	{"edge", "Microsoft Edge", []string{"microsoft-edge-stable", "microsoft-edge", "msedge"}},
	{"brave", "Brave Browser", []string{"brave-browser", "brave-browser-stable", "brave"}},
}

func BrowserID(exe string) string {
	base := strings.ToLower(filepath.Base(exe))
	for _, b := range browsers {
		if strings.EqualFold(base, b.name) || slices.Contains(b.binaries, base) {
			if base == "chrome" && strings.Contains(strings.ToLower(filepath.Dir(exe)), "chromium") {
				return "chromium"
			}
			return b.id
		}
	}
	return ""
}

func commandArgs(raw []byte) string {
	var out strings.Builder
	for arg := range bytes.SplitSeq(raw, []byte{0}) {
		if len(arg) == 0 {
			continue
		}
		if bytes.IndexByte(arg, '"') >= 0 {
			return ""
		}
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		quoted := bytes.ContainsAny(arg, " \t\n\r")
		if quoted {
			out.WriteByte('"')
		}
		out.Write(arg)
		if quoted {
			out.WriteByte('"')
		}
	}
	return out.String()
}

// Linux tcp rows encode the local IPv4 address in native byte order.
func tcpInodes(r io.Reader) map[string]int {
	ports := make(map[string]int)
	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		row := strings.Fields(scanner.Text())
		if len(row) < 10 || row[3] != "0A" || row[9] == "0" {
			continue
		}
		address, hex, ok := strings.Cut(row[1], ":")
		if !ok || address != "0100007F" || len(hex) != 4 {
			continue
		}
		if port, err := strconv.ParseUint(hex, 16, 16); err == nil && port != 0 {
			ports["socket:["+row[9]+"]"] = int(port)
		}
	}
	return ports
}

func recordOwner(owners map[int]int, port, pid int) {
	if old, exists := owners[port]; exists && old != pid {
		// Shared descriptors and SO_REUSEPORT make ownership ambiguous.
		owners[port] = 0
	} else {
		owners[port] = pid
	}
}

func parsePS(data []byte) []Process {
	var result []Process
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		i := strings.IndexAny(line, " \t")
		if i <= 0 {
			continue
		}
		pid, err := strconv.Atoi(line[:i])
		exe := strings.TrimSpace(line[i:])
		if err == nil && pid > 0 && strings.HasPrefix(exe, "/") {
			result = append(result, Process{pid, exe})
		}
	}
	return result
}

func parseLsof(data []byte) map[int]int {
	out := map[int]int{}
	pid := 0
	for line := range strings.Lines(string(data)) {
		line = strings.TrimSpace(line)
		if s, ok := strings.CutPrefix(line, "p"); ok {
			pid, _ = strconv.Atoi(s)
		} else if s, ok := strings.CutPrefix(line, "n127.0.0.1:"); ok && pid > 0 {
			if port, err := strconv.ParseUint(strings.TrimSuffix(s, " (LISTEN)"), 10, 16); err == nil && port > 0 {
				recordOwner(out, int(port), pid)
			}
		}
	}
	return out
}

func psCommandLine(data []byte) string {
	// ps flattens argv. Preserve spaces in the profile path up to the next
	// Chromium switch (e.g. ~/Library/Application Support).
	cmd := strings.TrimSpace(string(data))
	const flag = " --user-data-dir="
	before, after, ok := strings.Cut(cmd, flag)
	if !ok {
		return cmd
	}
	value, rest, ok := strings.Cut(after, " --")
	if !ok {
		return before + " \"--user-data-dir=" + strings.TrimSuffix(value, " about:blank") + "\""
	}
	return before + " \"--user-data-dir=" + value + "\" --" + rest
}
