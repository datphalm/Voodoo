package quickstart

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Use the same scripts a reader runs. Each owns its Sidecar, data folder,
// loopback endpoints and driver children. No desktop or model is involved.
func TestQuickstarts(t *testing.T) {
	python := "python3"
	if runtime.GOOS == "windows" {
		python = "python"
	}
	need := func(name string, t *testing.T) {
		t.Helper()
		if _, err := exec.LookPath(name); err != nil {
			if os.Getenv("VOODOO_SDK_REQUIRED") == "1" {
				t.Fatal(err)
			}
			t.Skipf("install %s to run this example", name)
		}
	}
	need(python, t)
	cli := filepath.Join(t.TempDir(), "voodoo.exe")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-mod=readonly", "-o", cli, "../../cmd/voodoo").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("VOODOO_EXAMPLE_CLI", cli)
	for _, tc := range []struct{ script, driver, want string }{
		{"wish", "", "false (revision 2)"},
		{"mcp", "", "inspect_vdp found demo"},
		{"debug", "", "VDP diff showed false -> true"},
		{"portable", "", "Python -> locked mod -> Go. Write and rollback verified."},
		{"vdp", "go", "true (revision 1)"},
		{"vdp", "python", "true (revision 1)"},
		{"vdp", "typescript", "true (revision 1)"},
	} {
		t.Run(filepath.Join(tc.script, tc.driver), func(t *testing.T) {
			if tc.driver == "typescript" {
				need("node", t)
			}
			args := []string{"-B", "-E", "-S", tc.script + ".py"}
			if tc.driver != "" {
				args = append(args, tc.driver)
			}
			out, err := exec.CommandContext(t.Context(), python, args...).CombinedOutput()
			if err != nil || !bytes.Contains(out, []byte(tc.want)) {
				t.Fatalf("%v: %s", err, out)
			}
		})
	}
}
