package main

import (
	"os"
	"os/exec"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("VOODOO_TEST_GO_LAMP") == "1" {
		main()
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestExampleRejectsMissingSession(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOODOO_TEST_GO_LAMP", "1")
	t.Setenv("VOODOO_VDP_TOKEN", "")
	t.Setenv("VOODOO_VDP_SESSION", "")
	cmd := exec.CommandContext(t.Context(), exe)
	stdout, err := cmd.Output()
	if cmd.ProcessState == nil || cmd.ProcessState.ExitCode() != 1 || err == nil || len(stdout) != 0 {
		t.Fatal(err, string(stdout))
	}
}
