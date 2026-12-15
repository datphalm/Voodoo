//go:build !windows

package driverkit

import (
	"errors"
	"os"
)

type launchPins struct{}

func (launchPins) Target(string) (*os.File, error) { return nil, errors.ErrUnsupported }
func (launchPins) Close() error                    { return nil }
