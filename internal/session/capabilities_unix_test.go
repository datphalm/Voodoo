//go:build linux || darwin

package session

import (
	"errors"
	"strings"
	"testing"

	"voodoo/internal/graft"
	"voodoo/internal/layer"
	"voodoo/internal/uia"
)

func TestWindowsCapabilitiesUnavailable(t *testing.T) {
	h := testHost(t)
	check := func(op, feature string, err error) {
		t.Helper()
		if !errors.Is(err, errors.ErrUnsupported) || !strings.Contains(err.Error(), "Windows") || !strings.Contains(err.Error(), feature) {
			t.Errorf("%s: missing Windows %s diagnostic: %v", op, feature, err)
		}
	}
	for _, hwnd := range []uintptr{0, 1234} {
		for _, op := range []string{"native.apply", "graft.attach", "layer.attach"} {
			_, err := h.run(t.Context(), op, raw(Request{
				Target: "local", PID: 42, HWND: hwnd, Source: 5678,
				From: "mods/window-portal", Name: "window-portal",
			}))
			check(op, "DWM", err)
		}
	}
	w := h.work["local"]
	if w.overlay != nil || w.mirror != nil || len(w.claims) != 0 {
		t.Fatal("unsupported request acquired native resources")
	}
	_, err := layer.WindowForPID(42)
	check("WindowForPID", "DWM", err)
	_, err = layer.Attach(t.Context(), 1234, layer.Options{})
	check("layer.Attach", "DWM", err)
	_, err = graft.Attach(1234, 5678, graft.Options{})
	check("graft.Attach", "DWM", err)
	_, err = uia.New(t.Context(), uia.Options{PID: 42, AllowWrite: true})
	check("uia.New", "UIA", err)
	// ReadValues is best-effort. AT-SPI and AX can still inspect names.
	reader, err := uia.New(t.Context(), uia.Options{PID: 42, ReadValues: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	check("uia.Recover", "UIA", uia.Recover(t.Context(), uia.Receipt{}))
}
