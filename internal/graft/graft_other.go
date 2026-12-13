//go:build !windows

package graft

import "errors"

func (*Thumbnail) register() error        { return errors.ErrUnsupported }
func (*Thumbnail) resolve(*Options) error { return errors.ErrUnsupported }
func (*Thumbnail) update(*[45]byte) error { return errors.ErrUnsupported }
func (*Thumbnail) unregister() error      { return errors.ErrUnsupported }
