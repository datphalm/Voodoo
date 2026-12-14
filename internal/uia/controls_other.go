//go:build !windows

package uia

import (
	"context"
	"errors"

	"voodoo/internal/graph"
)

func connect(opts Options) (backend, error) {
	if opts.AllowWrite {
		return backend{}, errors.ErrUnsupported
	}
	snapshot, release, err := open(opts)
	if err != nil {
		return backend{}, err
	}
	return backend{snapshot: func(ctx, stop context.Context, _ graph.NodeID) ([]graph.Node, error) {
		return snapshot(ctx, stop)
	}, release: func() error { release(); return nil }}, nil
}

func Recover(context.Context, Receipt) error { return errors.ErrUnsupported }
