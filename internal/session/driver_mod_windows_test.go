//go:build windows && amd64

package session

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
)

func TestDriverHandleRollbackRetry(t *testing.T) {
	if _, err := os.Stat("C:/msys64/ucrt64/bin/gcc.exe"); errors.Is(err, os.ErrNotExist) {
		t.Skipf("SKIPPED_MISSING_TOOLCHAIN: %v", err)
	}
	dir, err := filepath.Abs("../../drivers/native")
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := os.MkdirTemp(filepath.Join(dir, "testdata", "fixture"), "e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(bundle); err != nil {
			t.Error(err)
		}
	})
	ctx := t.Context()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-File", "./build.ps1", "-TestRun", filepath.Base(bundle))
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("native build: %v\n%s", err, out)
	}
	// Compile before testHost isolates LOCALAPPDATA and HOME, preserving
	// the caller's normal Go build cache across test runs.
	second := filepath.Join(bundle, "second-provider.exe")
	build := exec.CommandContext(ctx, "go", "build", "-mod=readonly", "-o", second, "../../drivers/net")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("net build: %v\n%s", err, out)
	}
	t.Setenv("VOODOO_DRIVER_DIR", bundle)
	h := testHost(t)
	c := testControl{t, h, "local"}
	req, err := LocalDriverRequest(ctx, "../../examples/drivers/recipes/native/mod.toml", false)
	if err != nil {
		t.Fatal(err)
	}
	result := c.call("driver.apply", req).(map[string]any)
	handle := result["handle"].(string)
	undo := Request{Name: handle}
	h.mu.Lock()
	w := h.work["local"]
	client := w.vdp["native"]
	h.mu.Unlock()
	check := func(score string, claims int) {
		t.Helper()
		cell := c.call("graph.read", Request{Node: "native/fixture", Name: "score"}).(graph.StateCell)
		if string(cell.Value) != score {
			t.Fatalf("score %s, want %s", cell.Value, score)
		}
		pending, err := journal.Default().Pending(ctx)
		if err != nil || len(pending) != claims {
			t.Fatalf("driver claims %d, want %d: %v", len(pending), claims, err)
		}
	}
	check("325", 1)
	c.reject("graph.write", Request{Node: "native/fixture", Name: "score", Value: raw(707)})
	// A newer driver-private receipt prevents the first rollback. This
	// exercises the real SDK undo order without exposing a receipt to CLI.
	extra, err := client.Write(ctx, graph.Write{Cell: graph.CellRef{Node: "fixture", Name: "score"}, Value: raw(707)})
	if err != nil || extra.UndoID == "" {
		t.Fatal("second write", err)
	}
	c.reject("undo.handle", undo)
	check("707", 1)
	if !w.mods.Draining(req.Name) {
		t.Fatal("a rejected rollback discarded the installation")
	}
	if err := client.Rollback(ctx, extra.UndoID); err != nil {
		t.Fatal(err)
	}
	check("325", 1)
	if reply := raw(c.call("undo.handle", undo)); bytes.Contains(reply, []byte("undoId")) || w.mods.Len() != 0 {
		t.Fatal("undo leaked a receipt or retained the mod")
	}
	c.reject("undo.handle", undo)
	if pending, err := journal.Default().Pending(ctx); err != nil || len(pending) != 0 {
		t.Fatalf("claims after retry %d: %v", len(pending), err)
	}
	scan, err := NativeToolRequest("verify_score", raw(map[string]any{}))
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(bundle, "voodoo-driver-native.exe")
	c.call("vdp.connect", Request{Config: raw(DriverRequest{Command: path})})
	c.call("native.tool", scan)
	c.call("vdp.disconnect", Request{Name: "native"})
	c.reject("native.tool", scan)
	// The same bytes, under an unapproved path, cannot grant scanner access.
	alias := filepath.Join(bundle, "unregistered.exe")
	if err := os.Rename(path, alias); err != nil {
		t.Fatal(err)
	}
	c.call("vdp.connect", Request{Config: raw(DriverRequest{Command: alias})})
	c.reject("native.tool", scan)
	c.call("vdp.disconnect", Request{Name: "native"})
	// A real driver that negotiates a different identity must be reaped
	// before registration, even if the bundled executable name matches.
	if err := os.Rename(second, path); err != nil {
		t.Fatal(err)
	}
	c.reject("driver.apply", req)
	if pending, err := journal.Default().Pending(ctx); err != nil || len(pending) != 0 || len(w.graph.Providers()) != 0 || w.mods.Len() != 0 {
		t.Fatalf("provider mismatch left live state, pending %d: %v", len(pending), err)
	}
}
