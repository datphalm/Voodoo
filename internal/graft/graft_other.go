//go:build !windows

package graft

import (
	"errors"
	"fmt"
)

var errNoDWM = fmt.Errorf("window thumbnails require Windows with Desktop Window Manager (DWM): %w", errors.ErrUnsupported)

func (*Thumbnail) register() error        { return errNoDWM }
func (*Thumbnail) resolve(*Options) error { return errNoDWM }
func (*Thumbnail) update(*[45]byte) error { return errNoDWM }
func (*Thumbnail) unregister() error      { return errNoDWM }
