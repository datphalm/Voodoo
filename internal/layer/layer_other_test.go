//go:build !windows

package layer

import (
	"errors"
	"testing"
)

func TestNoDesktop(t *testing.T) {
	for _, opts := range []Options{{Text: "hello"}, {presence: true}} {
		if o, err := Attach(t.Context(), 1, opts); o != nil || !errors.Is(err, errors.ErrUnsupported) {
			t.Fatal(o, err)
		}
	}
	if hwnd, err := WindowForPID(1); hwnd != 0 || !errors.Is(err, errors.ErrUnsupported) {
		t.Fatal(hwnd, err)
	}
}
