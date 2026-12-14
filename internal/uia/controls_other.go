//go:build !windows

package uia

import (
	"context"
	"errors"
	"fmt"

	"voodoo/internal/graph"
)

var errNoPatterns = fmt.Errorf("UIA control patterns require Windows. For read-only inspection, omit --values (%w)", errors.ErrUnsupported)

func connect(opts Options) (backend, error) {
	if opts.AllowWrite || opts.ReadValues {
		return backend{}, errNoPatterns
	}
	snapshot, release, err := open(opts)
	if err != nil {
		return backend{}, err
	}
	return backend{snapshot: func(ctx, stop context.Context, _ graph.NodeID) ([]graph.Node, error) {
		return snapshot(ctx, stop)
	}, release: func() error { release(); return nil }}, nil
}

func Recover(context.Context, Receipt) error { return errNoPatterns }
