package driverkit

import (
	"encoding/json"
	"os"
	"os/exec"
	"testing"
)

func TestFixtureEnvironment(t *testing.T) {
	const child = "fixture-environment"
	private := []string{
		"VOODOO_VDP_TOKEN", "voodoo_vdp_session", "VOODOO_VDP_OWNED",
		"VOODOO_RELAY_TOKEN", "VOODOO_SIDECAR_TOKEN", "VOODOO_DRIVER_DIR",
		"GITHUB_TOKEN", "DEVELOPER_TEST_SECRET", "PYTHONPATH",
		"_JAVA_OPTIONS", "JAVA_TOOL_OPTIONS", "JDK_JAVA_OPTIONS",
		"CORECLR_ENABLE_PROFILING", "DOTNET_STARTUP_HOOKS",
	}
	if os.Args[len(os.Args)-1] == child {
		exposed := 0
		for _, key := range private {
			if _, ok := os.LookupEnv(key); ok {
				exposed++
			}
		}
		if err := json.NewEncoder(os.Stdout).Encode(Object{"exposed": exposed, "layer": os.Getenv("VK_LAYER_PATH"), "pid": os.Getpid()}); err != nil {
			t.Fatal(err)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range private {
		t.Setenv(key, "test-only")
	}
	layerDir := t.TempDir()
	t.Setenv("VK_LAYER_PATH", layerDir)
	c, err := Launch(exec.CommandContext(t.Context(), exe, "-test.run=^TestFixtureEnvironment$", child))
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := c.Close(); err != nil {
			t.Error(err)
		}
	}()
	result, err := c.Call("check")
	if err != nil || result["pid"] != float64(c.PID()) || result["layer"] != layerDir || result["exposed"] != float64(0) {
		t.Fatalf("fixture environment check failed: %v, %v", result, err)
	}
}
