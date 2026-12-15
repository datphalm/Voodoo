package main

import (
	"bytes"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("VOODOO_TEST_SYSMON") == "driver" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestDriverStartup(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	const token = "sysmon-example-credential"
	platform := "requires Windows"
	if runtime.GOOS == "windows" {
		platform = "positive PID"
	}
	for _, tc := range []struct {
		name    string
		args    []string
		session string
		exit    int
		want    string
	}{
		{"help", []string{"--help"}, "", 0, "-interval"},
		{"positional", []string{"extra"}, "", 1, "unexpected positional arguments"},
		{"duration", []string{"--interval", "soon"}, "demo", 2, "invalid value"},
		{"pid", []string{"--pid", "bad"}, "demo", 2, "invalid value"},
		{"no session", nil, "", 1, "invalid v1 session"},
		{"provider", []string{"--pid", "0", "--interval", "100ms"}, "demo", 1, platform},
		{"interval", []string{"--interval", "99ms"}, "demo", 1, platform},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), exe, tc.args...)
			cmd.Env = append(cmd.Environ(), "VOODOO_TEST_SYSMON=driver", "VOODOO_VDP_SESSION="+tc.session, "VOODOO_VDP_TOKEN="+token)
			var stdout, stderr bytes.Buffer
			cmd.Stdout, cmd.Stderr = &stdout, &stderr
			err := cmd.Run()
			if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != tc.exit || stdout.Len() != 0 || !strings.Contains(stderr.String(), tc.want) || strings.Contains(stderr.String(), token) {
				t.Fatalf("startup %v, stdout %q, stderr %q", err, &stdout, &stderr)
			}
		})
	}
}
