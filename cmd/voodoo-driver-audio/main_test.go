package main

import (
	"strings"
	"testing"

	"voodoo/internal/vdp"
)

func TestDriverArguments(t *testing.T) {
	t.Setenv("VOODOO_VDP_SESSION", "")
	t.Setenv("VOODOO_VDP_TOKEN", "")
	if err := run(t.Context(), nil); err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatal(err)
	}
	h, err := vdp.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOODOO_VDP_SESSION", h.Session)
	t.Setenv("VOODOO_VDP_TOKEN", h.Token)
	for _, args := range [][]string{{"unexpected"}, {"--pid", "4294967296"}, {"--allow-write"}, {"--threshold", "0"}, {"--threshold", "NaN"}, {"--interval", "1ms"}, {"--interval", "wrong"}} {
		if err := run(t.Context(), args); err == nil {
			t.Fatal(args)
		}
	}
}
