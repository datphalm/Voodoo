//go:build windows && amd64

package drivers_test

import (
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
)

// Verification must mutate the live JVM and undo it. A correct final score by
// itself would also be compatible with verification having done nothing.
func (c hostCLI) checkWish(t *testing.T) {
	dir := t.TempDir()
	compile := func(backend string) string {
		t.Helper()
		input := filepath.Join(dir, backend+".json")
		out := filepath.Join(dir, backend)
		spec := `{"id":"vm-jvm","target":"local","action":"vdp.invoke","driver":"vm","backend":"` + backend + `","name":"recipe.apply","args":{"path":"/root/player/score","value":325}}`
		if err := os.WriteFile(input, []byte(spec), 0600); err != nil {
			t.Fatal(err)
		}
		c.cli(t, "wish", "compile", input, "--out", out)
		pkg, err := modpkg.LoadLocalDriver(t.Context(), out, false)
		if err != nil || pkg.Manifest.Lock == nil || !pkg.Manifest.Lock.Required {
			t.Fatal("wish did not compile an intact lock-bound package", err)
		}
		return out
	}
	jvm, python := compile("jvm"), compile("python")
	c.reject(t, "wish", "verify", jvm)
	driverClaims(t, 0)
	path := filepath.Join(os.Getenv("VOODOO_DRIVER_DIR"), "vm", "voodoo-driver-vm.exe")
	c.command(t, "", true, "vdp", "connect", "--command", path, "--json", "--", "-backend", "jvm")
	waitDriver := pin(t, uint32(driverClaims(t, 1)[0].PID))
	waitVM := pin(t, parse[uint32](t, c.read(t, "vm/root", "pid")))
	score := func() graph.StateCell {
		t.Helper()
		return parse[graph.StateCell](t, c.cli(t, "graph", "read", "vm/player", "score"))
	}
	before := score()
	if string(before.Value) != "100" {
		t.Fatal("unexpected initial JVM state")
	}
	c.reject(t, "wish", "verify", python)
	if score().Revision != before.Revision {
		t.Fatal("mismatched backend changed the JVM")
	}
	if !parse[struct{ Verified bool }](t, c.cli(t, "wish", "verify", jvm)).Verified {
		t.Fatal("wish verification failed")
	}
	if after := score(); string(after.Value) != "100" || after.Revision != before.Revision+2 {
		t.Fatal("verification failed to mutate and restore the live JVM", after)
	}
	c.cli(t, "vdp", "disconnect", "vm")
	waitDriver()
	waitVM()
	driverClaims(t, 0)
	handle := appliedHandle(t, c.cli(t, "apply", jvm, "local"), "vm-jvm")
	exited := append(c.verifyRecipe(t, "vm-jvm"), pin(t, uint32(driverClaims(t, 1)[0].PID)))
	c.cli(t, "undo", handle)
	for _, done := range exited {
		done()
	}
	driverClaims(t, 0)

	// Changing only whitespace and recomputing the on-disk lock must not
	// authorize a request created for an earlier set of bytes.
	req, err := session.LocalDriverRequest(t.Context(), jvm, false)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(jvm, "mod.toml")
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, append(data, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	c.reject(t, "apply", jvm, "local")
	c.reject(t, "wish", "verify", jvm)
	if err := runtime.WriteLock(jvm); err != nil {
		t.Fatal(err)
	}
	if _, err := session.LocalDriverRequest(t.Context(), jvm, false); err != nil {
		t.Fatal("new lock must validate", err)
	}
	if _, err := sidecar.Call(t.Context(), &c.info, "driver.apply", req); err == nil {
		t.Fatal("replaced package authorized stale request")
	}
	driverClaims(t, 0)
}
