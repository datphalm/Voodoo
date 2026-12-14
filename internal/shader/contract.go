package shader

import (
	"context"
	"encoding/json"
	"sync"
)

type CanvasContextInfo struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Width    int             `json:"width"`
	Height   int             `json:"height"`
	Draws    uint64          `json:"draws"`
	Programs []ShaderProgram `json:"programs,omitempty"`
}

type ShaderProgram struct {
	ID       string        `json:"id"`
	Vertex   string        `json:"vertex"`
	Fragment string        `json:"fragment"`
	Uniforms []UniformSpec `json:"uniforms,omitempty"`
}

type UniformSpec struct {
	Name  string          `json:"name"`
	Type  string          `json:"type"`
	Size  int             `json:"size"`
	Value json.RawMessage `json:"value,omitempty"`
}

type ShaderPatch struct {
	Mod      string          `json:"mod"`
	Canvas   string          `json:"canvas"`
	Program  string          `json:"program,omitempty"`
	Uniform  string          `json:"uniform,omitempty"`
	Value    json.RawMessage `json:"value,omitempty"`
	Pass     string          `json:"pass,omitempty"`
	Fragment string          `json:"fragment,omitempty"`
}

// The callbacks share one pinned CDP page. Init scripts run before page code.
type ShaderInstrumentor struct {
	Eval       func(context.Context, string) (json.RawMessage, error)
	AddInit    func(context.Context, string) (string, error)
	RemoveInit func(context.Context, string) error
	Call       func(context.Context, string, any, any) error

	mu        sync.Mutex
	initID    string
	installed bool
}
