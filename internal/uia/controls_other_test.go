//go:build !windows

package uia

import (
	"errors"
	"testing"
)

func TestControlActionsRequireWindows(t *testing.T) {
	if p, err := New(t.Context(), Options{PID: 1, AllowWrite: true}); p != nil || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(p, err)
	}
	if err := Recover(t.Context(), Receipt{}); !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(err)
	}
}
