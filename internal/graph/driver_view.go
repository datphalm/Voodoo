package graph

import (
	"bytes"
	"encoding/json"
	"slices"
)

// PublicDriverNodes produces the read-only view of the cooperative fixtures
// used for diagnostics. Never mask the source graph in place: writes, undo
// and diff capture depend on its original values and revision numbers.
func PublicDriverNodes(nodes []Node) []Node {
	out := slices.Clone(nodes)
	for i := range out {
		n := &out[i]
		if n.Kind != VDP {
			continue
		}
		switch n.Provider {
		case "native", "vm", "net", "gfx":
		default:
			continue
		}
		n.Attributes = nil
		n.Actions = slices.Clone(n.Actions)
		for j := range n.Actions {
			n.Actions[j].Schema = nil
		}
		n.Cells = slices.Clone(n.Cells)
		for j := range n.Cells {
			cell := &n.Cells[j]
			cell.Value = publicDriverValue(n.Provider+"."+cell.Name, cell.Value)
		}
	}
	return out
}

func publicDriverValue(name string, raw json.RawMessage) json.RawMessage {
	switch name {
	case "net.rules":
		return ruleSummary(raw)
	case "net.server":
		return publicCounters(raw, "active", "connections", "http", "ws", "h2", "chunked", "binaryWS")
	case "gfx.stats":
		return publicCounters(raw, "frames", "wireframe", "depth", "coloredPixels", "litPixels", "totalPixels", "livePipelines", "deviceRemoved", "completedFence", "draw")
	case "gfx.backend", "vm.backend":
		switch string(raw) {
		case `"dx11"`, `"dx12"`, `"vulkan"`, `"opengl"`, `"jvm"`, `"python"`, `"dotnet"`, `"unreal"`, `"unity"`:
			return bytes.Clone(raw)
		}
	case "gfx.pixel", "vm.loadout", "vm.velocity", "vm.inventory":
		var values []float64
		if len(raw) <= 2048 && json.Unmarshal(raw, &values) == nil && values != nil && len(values) <= 32 {
			return bytes.Clone(raw)
		}
	case "native.pid", "native.handles", "native.score", "native.scale", "native.value", "native.paused", "native.guarded", "native.walRecords", "native.patch",
		"gfx.wireframe", "gfx.frames", "gfx.depth", "gfx.pid", "gfx.handles", "net.tracing",
		"vm.pid", "vm.level", "vm.score", "vm.active", "vm.enabled", "vm.x", "vm.y", "vm.z", "vm.collections":
		if publicScalar(raw) {
			return bytes.Clone(raw)
		}
	}
	return json.RawMessage(`"[redacted]"`)
}

// Even allowlisted keys must not pass through a nested object or a free
// text string when the provider sends a different shape.
func publicScalar(raw json.RawMessage) bool {
	if len(raw) == 0 || len(raw) > 64 {
		return false
	}
	if raw[0] == '-' || raw[0] >= '0' && raw[0] <= '9' {
		return json.Valid(raw)
	}
	return bytes.Equal(raw, []byte("true")) || bytes.Equal(raw, []byte("false"))
}

func publicCounters(raw json.RawMessage, names ...string) json.RawMessage {
	var source map[string]json.RawMessage
	if json.Unmarshal(raw, &source) != nil || source == nil {
		return json.RawMessage(`"[redacted]"`)
	}
	out := make(map[string]json.RawMessage, len(names))
	for _, name := range names {
		if v := source[name]; publicScalar(v) {
			out[name] = v
		}
	}
	b, _ := json.Marshal(out)
	return b
}

type rulePreview struct {
	Scope     string `json:"scope"`
	FromBytes int    `json:"fromBytes"`
	ToBytes   int    `json:"toBytes"`
}

func ruleSummary(raw json.RawMessage) json.RawMessage {
	var rules []struct{ Scope, From, To string }
	if len(raw) > 64<<10 || json.Unmarshal(raw, &rules) != nil || len(rules) > 16 {
		return json.RawMessage(`"[redacted]"`)
	}
	out := make([]rulePreview, 0, len(rules))
	for _, r := range rules {
		if r.Scope != "both" && r.Scope != "http" && r.Scope != "ws" {
			return json.RawMessage(`"[redacted]"`)
		}
		out = append(out, rulePreview{r.Scope, len(r.From), len(r.To)})
	}
	b, _ := json.Marshal(out)
	return b
}
