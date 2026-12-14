//go:build !windows

package sysmon

import (
	"fmt"
	"time"

	"voodoo/internal/graph"
)

func New(int, time.Duration) (graph.GraphProvider, error) {
	return nil, fmt.Errorf("sysmon requires Windows IP Helper and process counters: %w", graph.ErrUnsupported)
}
