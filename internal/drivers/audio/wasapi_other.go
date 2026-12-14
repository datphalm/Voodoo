//go:build !windows

package audio

import (
	"fmt"

	"voodoo/internal/graph"
)

func open(uint32) (mixer, error) {
	return nil, fmt.Errorf("audio: Windows Core Audio required: %w", graph.ErrUnsupported)
}
