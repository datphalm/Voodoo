//go:build !windows

package layer

import (
	"context"
	"errors"
	"fmt"
)

var errNoDesktop = fmt.Errorf("native overlays require a Windows desktop with DWM: %w", errors.ErrUnsupported)

func (*Overlay) run(context.Context, uintptr, Options, chan struct{}) error {
	return errNoDesktop
}
func (*Overlay) signal() error          { return errNoDesktop }
func WindowForPID(int) (uintptr, error) { return 0, errNoDesktop }
