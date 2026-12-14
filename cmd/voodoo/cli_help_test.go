package main

import (
	"encoding/json"
	"flag"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/target"
)

// Exercise the real dispatcher with separate stdout/stderr captures.
func cliResult(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	oldOut, oldErr := os.Stdout, os.Stderr
	defer func() { os.Stdout, os.Stderr = oldOut, oldErr }()
	capture := func() *os.File {
		f, err := os.CreateTemp(t.TempDir(), "cli")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { f.Close() })
		return f
	}
	os.Stdout, os.Stderr = capture(), capture()
	read := func(f *os.File) string {
		if _, err := f.Seek(0, io.SeekStart); err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(f)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		return string(b)
	}
	status := runCLI(args)
	return status, read(os.Stdout), read(os.Stderr)
}

func TestCLIHelp(t *testing.T) {
	isolateCLI(t)
	_, root, _ := cliResult(t, "--help")
	for cmd := range examples {
		if !strings.Contains(root, "voodoo "+cmd) {
			t.Errorf("missing %s in root usage", cmd)
		}
		for _, sub := range append([]string{""}, strings.Fields(commandOperations(cmd))...) {
			t.Run(strings.TrimSpace(cmd+" "+sub), func(t *testing.T) {
				args := []string{cmd}
				if sub != "" {
					args = append(args, sub)
				}
				code, out, stderr := cliResult(t, append(args, "--help")...)
				if code != 0 || stderr != "" || !strings.Contains(out, "voodoo "+strings.Join(args, " ")) || !strings.Contains(out, "--help") || strings.Contains(out, "[]") {
					t.Errorf("%v: exit %d, stdout=%q stderr=%q", args, code, out, stderr)
				}
				if cmd == "wish" && sub == "verify" && strings.Contains(out, "--from-trace") {
					t.Error("unrelated flag shown")
				}
			})
		}
	}
	for _, args := range [][]string{{"mcp", "-h"}, {"help", "mcp"}, {"help", "wish", "compile"}, {"help", "watch", "start"}, {"watch", "--tab", "start", "status", "-h"}} {
		if code, out, stderr := cliResult(t, args...); code != 0 || stderr != "" || !strings.Contains(out, "Usage:") {
			t.Errorf("%v: exit %d, got %q %q", args, code, out, stderr)
		}
	}
	if _, err := os.Stat(target.DataDir()); !os.IsNotExist(err) {
		t.Error("help created user state")
	}
}

func TestCLIRejectsAmbiguousInput(t *testing.T) {
	isolateCLI(t)
	for _, args := range [][]string{
		{"nonexistent"}, {"mcp", "--bad-flag"}, {"scan", "stray"}, {"doctor", "--", "stray"}, {"watch", "start", "app"},
		{"help", "wish", "nonsense"}, {"help", "_keep"}, {"graph", "unknown", "--help"}, {"version", "--bogus"},
		{"attach", "test", "stray"}, {"inject", "test", "example.js", "stray"}, {"apply", "pkg", "app", "stray"},
		{"inspect", "test", "stray"}, {"clone", "test", "stray"}, {"heal", "test", "app", "stray"}, {"watch", "test", "example.js", "stray"},
		{"sidecar", "start", "stray"}, {"sidecar", "stop", "--foreground"}, {"sidecar", "start", "--port", "65536"},
		{"attach", "test", "--timeout", "-1s"}, {"undo", "target", "--mod"}, {"undo", "--app="}, {"undo", "--mod="}, {"undo", "--mod", "--json"},
		{"graph", "write", "node", "field"}, {"graph", "watch", "--duration", "0s"}, {"vdp", "connect"}, {"vdp", "connect", "--pipe", "a", "--command", "b"},
	} {
		if code, out, stderr := cliResult(t, args...); code == 0 || out != "" || stderr == "" {
			t.Errorf("%v: exit %d, got %q %q", args, code, out, stderr)
		}
	}
	if _, err := os.Stat(target.DataDir()); !os.IsNotExist(err) {
		t.Error("invalid commands created state")
	}
}

func TestCLIParsesInterleavedFlags(t *testing.T) {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	ok := fs.Bool("flag", false, "")
	index := fs.Int("index", 0, "")
	value := fs.String("value", "", "")
	args := []string{"input", "--index", "-1", "--flag", "second", "--value=--literal", "--", "--suffix"}
	if err := parseFlags(fs, args); err != nil || !*ok || *index != -1 || *value != "--literal" || strings.Join(fs.Args(), ",") != "input,second,--suffix" {
		t.Fatalf("interleaved parsing: %v, %+v", err, fs.Args())
	}
	if supervisorArgs([]string{"--tab", "start", "fixture", "script"}) || !supervisorArgs([]string{"--port", "9222", "start", "fixture", "mod"}) {
		t.Error("watch dispatch used an option value as its operation")
	}
}

func TestCLIJSON(t *testing.T) {
	isolateCLI(t)
	for _, args := range [][]string{{"version", "--json"}, {"--version", "--json"}, {"top", "--once", "--json"}, {"doctor"}, {"doctor", "--json"}, {"sidecar", "status", "--json"}, {"watch", "status", "--json"}, {"vdp", "list", "--json"}} {
		code, out, stderr := cliResult(t, args...)
		if code != 0 || stderr != "" || !json.Valid([]byte(out)) {
			t.Fatalf("%v: exit %d, stdout=%q stderr=%q", args, code, out, stderr)
		}
		if args[0] == "--version" && !strings.Contains(out, target.Version) {
			t.Fatalf("wrong version %s", out)
		}
	}
}

func TestCLIRejectsAmbiguousWishJSON(t *testing.T) {
	isolateCLI(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "input.json")
	out := filepath.Join(dir, "out")
	for _, bad := range []string{`{"id":"first","id":"second"}`, "{\"id\":\"\xff\"}"} {
		if err := os.WriteFile(file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		for _, args := range [][]string{{"wish", "compile", file, "--out", out}, {"wish", "compile", "--from-trace", file, "--out", out}} {
			code, stdout, stderr := cliResult(t, args...)
			if code == 0 || stdout != "" || !strings.Contains(stderr, "unique field names") {
				t.Fatalf("unexpected result %d %q %q", code, stdout, stderr)
			}
		}
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Error("invalid JSON created output")
	}
}
