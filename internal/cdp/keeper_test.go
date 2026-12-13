package cdp

import (
	"testing"
	"voodoo/internal/target"
)

func TestDryRunDoesNotAttach(t *testing.T) {
	// A Runtime without a Connect function fails immediately if dry-run touches CDP.
	var rt Runtime
	got, err := rt.Inject(t.Context(), target.App{ID: "chrome", Kind: target.KindChromium}, target.InjectOptions{Mod: &target.AppliedMod{}, DryRun: true})
	if err != nil || !got.DryRun || !got.Isolated || got.PID != 0 {
		t.Fatalf("%+v: %v", got, err)
	}
}
