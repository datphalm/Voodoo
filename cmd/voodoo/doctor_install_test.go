package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"voodoo/internal/target"
)

func sampleReceipt(t *testing.T, windows bool, count int) []byte {
	t.Helper()
	files := make(map[string]string)
	var lines strings.Builder
	for _, name := range installNames(windows)[:count] {
		files[name] = fmt.Sprintf("%x", sha256.Sum256([]byte(name)))
		fmt.Fprintf(&lines, "%s  %s\n", files[name], name)
	}
	if !windows {
		return []byte(lines.String())
	}
	schema := 2
	if count == 5 {
		schema = 1
	}
	data, err := json.Marshal(map[string]any{"schema": schema, "pathAdded": false, "files": files})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestReceiptFormats(t *testing.T) {
	for _, windows := range []bool{true, false} {
		for _, n := range []int{5, 9} {
			data := sampleReceipt(t, windows, n)
			hashes, ok := parseReceipt(data, windows)
			if !ok || len(hashes) != n {
				t.Fatalf("rejected %d files (windows=%t)", n, windows)
			}
			for i, name := range installNames(windows)[:n] {
				if hashes[i] != fmt.Sprintf("%x", sha256.Sum256([]byte(name))) {
					t.Fatalf("wrong hash for %s", name)
				}
			}
			for _, bad := range [][]byte{
				sampleReceipt(t, windows, n-1), data[:len(data)-1],
				bytes.Replace(data, []byte("voodoo-driver-audio"), []byte("../outside"), 1),
				bytes.Replace(data, []byte("voodoo-driver-fsclip"), []byte("voodoo-driver-audio"), 1),
				bytes.Replace(data, []byte(hashes[1]), bytes.Repeat([]byte("x"), 64), 1),
				bytes.Replace(data, []byte(hashes[2]), []byte("a3"), 1),
				append(bytes.Clone(data), data...),
			} {
				if _, ok := parseReceipt(bad, windows); ok {
					t.Errorf("accepted malformed receipt %q", bad)
				}
			}
		}
	}
	for _, extra := range []string{"\"schema\":2,", "\"foreign\":1,", "\"pathAdded\":true,"} {
		data := append([]byte("{"+extra), sampleReceipt(t, true, 9)[1:]...)
		if _, ok := parseReceipt(data, true); ok {
			t.Error("accepted extra key", extra)
		}
	}
	for _, change := range [][2]string{{"false", "null"}, {"false", "0"}, {"\"schema\":2", "\"schema\":1"}, {"\"schema\":2", "\"schema\":3"}} {
		data := bytes.Replace(sampleReceipt(t, true, 9), []byte(change[0]), []byte(change[1]), 1)
		if _, ok := parseReceipt(data, true); ok {
			t.Error("accepted", change)
		}
	}
}

func TestDoctorInstallChecks(t *testing.T) {
	dir := t.TempDir()
	windows := runtime.GOOS == "windows"
	names := installNames(windows)
	receipt := ".voodoo-install.sha256"
	if windows {
		receipt = ".voodoo-install.json"
	}
	write := func(name string, data []byte) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	cli := write(names[0], []byte(names[0]))
	if c := receiptCheck(cli); c.Status != "idle" {
		t.Fatal(c)
	}
	t.Setenv("PATH", t.TempDir())
	if c := pathCheck(cli); c.Status != "warn" || c.Fix == "" {
		t.Fatal(c)
	}
	t.Setenv("PATH", dir)
	if c := pathCheck(cli); c.Status != "ok" {
		t.Fatal(c)
	}
	for _, name := range names[1:] {
		write(name, []byte(name))
	}
	other := filepath.Join(dir, names[1])
	if c := pathCheck(other); c.Status != "warn" || !strings.Contains(c.Detail, "different") {
		t.Fatal(c)
	}
	for _, n := range []int{5, 9} {
		write(receipt, sampleReceipt(t, windows, n))
		if c := receiptCheck(cli); c.Status != "ok" || !strings.Contains(c.Detail, fmt.Sprintf("%d drivers", n-1)) {
			t.Fatal(c)
		}
		if c := receiptCheck(other); c.Status != "error" {
			t.Fatal(c)
		}
	}
	write(names[0], []byte("changed"))
	if err := os.Remove(other); err != nil {
		t.Fatal(err)
	}
	if c := receiptCheck(cli); c.Status != "error" || !strings.Contains(c.Detail, names[1]) ||
		!strings.Contains(c.Detail, "for "+names[0]+",") || strings.Contains(c.Detail, dir) {
		t.Fatal(c)
	}
	for _, data := range [][]byte{[]byte("sensitive path"), make([]byte, 16<<10+1)} {
		write(receipt, data)
		if c := receiptCheck(cli); c.Status != "error" || strings.Contains(c.Detail, "sensitive") {
			t.Fatal(c)
		}
	}
}

func TestDoctorDataAccessAndFormats(t *testing.T) {
	isolateCLI(t)
	path := target.DataDir()
	if c := dataCheck(path); c.Status != "idle" {
		t.Fatal(c)
	}
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	if c := dataCheck(path); c.Status != "ok" {
		t.Fatal(c)
	}
	if runtime.GOOS != "windows" {
		for _, mode := range []os.FileMode{0755, 0500} {
			if err := os.Chmod(path, mode); err != nil {
				t.Fatal(err)
			}
			if c := dataCheck(path); c.Status != "error" || !strings.Contains(c.Fix, "0700") {
				t.Fatal(c)
			}
		}
		if err := os.Chmod(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	if entries, err := os.ReadDir(path); err != nil || len(entries) != 0 {
		t.Fatal("data check modified state", entries, err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("secret-value"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, flag := range []string{"--human", "--json"} {
		code, out, stderr := cliResult(t, "doctor", flag)
		if code != 0 || stderr != "" || strings.Contains(out, "secret-value") || strings.Contains(out, path) ||
			!strings.Contains(out, "Config / data") || !strings.Contains(out, "Skipped") {
			t.Fatalf("unexpected doctor output %d %s %s", code, out, stderr)
		}
		if flag == "--json" {
			var report struct {
				WAL    string
				Checks []check
			}
			if err := json.Unmarshal([]byte(out), &report); err != nil || report.WAL != "skipped" || len(report.Checks) == 0 {
				t.Fatalf("bad JSON report %v: %s", err, out)
			}
		} else if !strings.Contains(out, "error       Config / data") || json.Valid([]byte(out)) {
			t.Fatalf("bad human report %q", out)
		}
	}
}

func TestCLIActionableErrors(t *testing.T) {
	isolateCLI(t)
	for _, tt := range []struct {
		args           []string
		code           int
		reason, action string
	}{
		{[]string{"absent"}, 2, "unknown command", "voodoo --help"},
		{[]string{"help", "trace", "bogus"}, 2, "invalid command", "voodoo --help"},
		{[]string{"mcp", "--arg"}, 2, "unexpected arguments", "voodoo mcp"},
		{[]string{"doctor", "--json", "--human"}, 1, "--human", "voodoo doctor --json"},
		{[]string{"doctor", "--human", "--out", "ignored"}, 1, "--human", "Omit --json and --out"},
		{[]string{"doctor", "--out"}, 1, "needs a value", "voodoo doctor --help"},
		{[]string{"graph", "write"}, 1, "two arguments", "voodoo graph write <node> <cell> --value JSON"},
		{[]string{"graph", "write", "n", "c", "--value", "{\"x\":1,\"x\":2}"}, 1, "unique field names", "voodoo graph write --help"},
		{[]string{"wish", "compile", "no-such-wish-file", "--out", t.TempDir()}, 1, "no-such-wish-file", "existing file"},
		{[]string{"vdp", "connect"}, 1, "requires --command", "voodoo vdp connect --help"},
		{[]string{"trace", "stop"}, 1, "no active session", "voodoo trace start"},
		{[]string{"diff", "compare", "a", "b"}, 1, "no active session", "voodoo diff capture"},
		{[]string{"vdp", "disconnect", "test"}, 1, "no active session", "voodoo vdp list"},
		{[]string{"scan", "unexpected"}, 1, "invalid arguments", "voodoo scan [--json]"},
	} {
		code, out, msg := cliResult(t, tt.args...)
		if code != tt.code || out != "" || !strings.Contains(msg, tt.reason) || !strings.Contains(msg, tt.action) {
			t.Errorf("%v got %d, %q, %q", tt.args, code, out, msg)
		}
	}
	if _, err := os.Lstat(target.DataDir()); !os.IsNotExist(err) {
		t.Fatalf("invalid commands created state: %v", err)
	}
}
