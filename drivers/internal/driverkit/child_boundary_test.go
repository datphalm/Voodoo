package driverkit

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestChildAuthorityBoundary(t *testing.T) {
	const mode = "environment-probe"
	const private = "parent-canary-value"
	if os.Args[len(os.Args)-1] == mode {
		leaked := false
		for _, kv := range os.Environ() {
			if strings.Contains(kv, private) {
				leaked = true
			}
		}
		if err := json.NewEncoder(os.Stdout).Encode(Object{
			"leaked": leaked, "pid": os.Getpid(), "channel": os.Getenv("VOODOO_VK_PIPES"),
			"layer": os.Getenv("VK_LAYER_PATH"),
		}); err != nil {
			t.Fatal(err)
		}
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, ch := range []string{"", "123,456"} {
		t.Run("channel="+ch, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, exe, "-test.run=^TestChildAuthorityBoundary$", mode)
			layer := t.TempDir()
			cmd.Env = append(cmd.Environ(), "VK_LAYER_PATH="+layer)
			for _, key := range []string{
				"VOODOO_VK_PIPES", "voodoo_vdp_token", "VOODOO_VDP_SESSION", "VOODOO_VDP_OWNED",
				"VOODOO_SIDECAR_CONTROL_TOKEN", "VOODOO_RELAY_TOKEN", "voodoo_driver_dir",
				"PATH_EXTRA", "DOTNET_ROOT_ALT", "AWS_SECRET_ACCESS_KEY", "OTHER",
			} {
				cmd.Env = append(cmd.Env, key+"="+private+"=tail")
			}
			child, err := LaunchWithLayer(cmd, ch)
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := child.Close(); err != nil {
					t.Error(err)
				}
			}()
			reply, err := child.Call("probe")
			if err != nil || reply["pid"] != float64(child.PID()) || reply["leaked"] != false ||
				reply["channel"] != ch || reply["layer"] != layer {
				t.Fatalf("fixture environment or identity mismatch: %v", err)
			}
		})
	}
}
