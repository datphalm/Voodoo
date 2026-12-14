//go:build !windows && !linux && !darwin

package uia

import (
	"context"
	"errors"
	"fmt"

	"voodoo/internal/graph"
)

func open(Options) (func(context.Context, context.Context) ([]graph.Node, error), func(), error) {
	return nil, nil, fmt.Errorf("UI Automation requires Windows: %w", errors.ErrUnsupported)
}
