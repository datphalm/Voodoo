//go:build !windows

package ghost

import (
	"context"
	"errors"
)

func NewWindow(uintptr) (*Window, error)              { return nil, errors.ErrUnsupported }
func (*Window) Click(context.Context, int, int) error { return errors.ErrUnsupported }
func (*Window) Key(context.Context, string) error     { return errors.ErrUnsupported }
func (*Window) Text(context.Context, string) error    { return errors.ErrUnsupported }
