package driverkit

import (
	"errors"
	"os/exec"
	"path/filepath"
)

// StartPlugin is the single-child case. A failed spawn must release its
// pins before another request retries the launch.
func (o *LaunchOptions) StartPlugin(dir, library string) (*Child, error) {
	start, err := o.Plugin(dir, library)
	if err != nil {
		return nil, err
	}
	c, err := start()
	if err != nil {
		return nil, errors.Join(err, o.Close())
	}
	return c, nil
}

// Plugin pins the operator-approved host and a fixed driver-owned extension
// before starting any children. The returned launcher can open independent
// pipes concurrently. Call Close on the options only after the last child.
func (o *LaunchOptions) Plugin(dir, library string) (func() (*Child, error), error) {
	host, err := o.Pin(".exe")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, library)
	if err = o.PinCompanions(dir, library); err != nil {
		return nil, err
	}
	return func() (*Child, error) {
		cmd := exec.Command(host, path)
		cmd.Dir = dir
		return Launch(cmd)
	}, nil
}
