//go:build !windows

package audio

import (
	"fmt"

	"voodoo/internal/graph"
)

func open(uint32) (mixer, error) {
	return nil, fmt.Errorf("audio: WASAPI is Windows-only. Run the driver on Windows with an active app audio session: %w", graph.ErrUnsupported)
}
