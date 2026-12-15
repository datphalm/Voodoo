//go:build !windows

package main

import (
	"errors"
	kit "voodoo/drivers/internal/driverkit"
)

func (*graphics) launchPreview(string) (*kit.Child, *previewLayer, error) {
	return nil, nil, errors.ErrUnsupported
}
