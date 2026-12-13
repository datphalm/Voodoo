//go:build !windows

package layer

import (
	"context"
	"errors"
)

func (*Overlay) run(context.Context, uintptr, Options, chan struct{}) error {
	return errors.ErrUnsupported
}
func (*Overlay) signal() error          { return errors.ErrUnsupported }
func WindowForPID(int) (uintptr, error) { return 0, errors.ErrUnsupported }
