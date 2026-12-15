package graph

import (
	"bytes"
	"encoding/json"
	"testing"
)

func TestPublicDriverNodes(t *testing.T) {
	inputs := []struct{ provider, name, raw, want string }{
		{"net", "rules", `[{"field":"secret","from":"secret","to":"đ","scope":"both"}]`, `[{"scope":"both","fromBytes":6,"toBytes":2}]`},
		{"net", "server", `{"active":5,"thumbprint":"secret","connections":{"secret":3}}`, `{"active":5}`},
		{"net", "rules", `[{"scope":"secret"}]`, `"[redacted]"`},
		{"gfx", "stats", `{"pipelineId":"secret","draw":1,"deviceRemoved":false,"frames":"secret"}`, `{"deviceRemoved":false,"draw":1}`},
		{"gfx", "shaderId", `"secret"`, `"[redacted]"`},
		{"gfx", "pixel", `[1,2,3,4]`, `[1,2,3,4]`},
		{"gfx", "pixel", `["secret"]`, `"[redacted]"`},
		{"gfx", "backend", `"dx12"`, `"dx12"`},
		{"vm", "displayName", `"secret"`, `"[redacted]"`},
		{"vm", "score", `{"score":"secret"}`, `"[redacted]"`},
		{"vm", "score", `-2147483648`, `-2147483648`},
		{"native", "address", `"secret"`, `"[redacted]"`},
		{"native", "unknown", `"secret"`, `"[redacted]"`},
	}
	for _, row := range inputs {
		t.Run(row.provider+"/"+row.name, func(t *testing.T) {
			node := Node{Provider: row.provider, Kind: VDP, Revision: 44,
				Attributes: AttributeMap{"data": json.RawMessage(`"secret"`)},
				Actions:    []ActionSpec{{Name: "status", Schema: json.RawMessage(`{"example":"secret"}`)}},
				Cells:      []StateCell{{Name: row.name, Value: json.RawMessage(row.raw), Revision: 11}}}
			view := PublicDriverNodes([]Node{node})
			encoded, err := json.Marshal(view)
			if err != nil || bytes.Contains(encoded, []byte("secret")) || view[0].Revision != 44 || view[0].Cells[0].Revision != 11 || string(view[0].Cells[0].Value) != row.want {
				t.Fatalf("incorrect projection %s: %v", encoded, err)
			}
			view[0].Cells[0].Value[0] = 0
			if len(node.Attributes) != 1 || node.Actions[0].Schema == nil || string(node.Cells[0].Value) != row.raw {
				t.Fatal("projection mutated or aliases the source graph")
			}
		})
	}
}
