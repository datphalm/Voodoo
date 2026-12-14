package chromium_test

import (
	"context"
	"os"
	"testing"
	"time"

	"voodoo/internal/chromium"
	"voodoo/internal/e2e/testdata/livechrome"
	"voodoo/internal/target"
)

func TestLiveIsolatedProfile(t *testing.T) {
	if os.Getenv("VOODOO_LIVE_TEST") != "1" {
		t.Skip("requires installed Chrome")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	b := livechrome.Start(t, ctx)
	d := chromium.New()
	res, err := d.Attach(ctx, b.App, target.AttachOptions{Tab: b.Session.TabID, Port: b.Session.Port})
	if err != nil || !res.Reused || res.PID != b.Session.PID || len(res.Targets) != 1 {
		t.Fatal("profile reuse", err)
	}
	for _, opts := range []target.AttachOptions{{Tab: "absent"}, {Port: b.Session.Port%65535 + 1}, {Relaunch: true}} {
		if _, err := d.Attach(ctx, b.App, opts); err == nil {
			t.Fatal("unexpected attach", opts)
		}
	}
	if _, err := d.Undo(ctx, b.App, target.UndoOptions{Isolated: true}); err == nil {
		t.Fatal("reported a nonexistent mod")
	}
}
