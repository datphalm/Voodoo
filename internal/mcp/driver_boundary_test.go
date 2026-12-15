package mcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"voodoo/internal/graph"
)

func TestDriverResultBoundary(t *testing.T) {
	const private = "fixture-do-not-export"
	nodes := []graph.Node{
		{ID: "net/loopback", Kind: graph.VDP, Provider: "net",
			Actions:    []graph.ActionSpec{{Name: "exchange", Schema: json.RawMessage(`{"example":"fixture-do-not-export"}`)}},
			Attributes: graph.AttributeMap{"note": json.RawMessage(`"fixture-do-not-export"`)},
			Cells: []graph.StateCell{
				{Name: "server", Value: json.RawMessage(`{"active":55,"payload":"fixture-do-not-export"}`), Revision: 1},
				{Name: "trace", Value: json.RawMessage(`[{"body":"fixture-do-not-export"}]`), Revision: 2},
				{Name: "rules", Value: json.RawMessage(`[{"scope":"both","from":"fixture-do-not-export","to":"ok"}]`), Revision: 3},
				{Name: "tracing", Value: json.RawMessage("true"), Revision: 4},
			}},
		{ID: "vm/local", Kind: graph.VDP, Provider: "vm", Cells: []graph.StateCell{
			{Name: "evidence", Value: json.RawMessage(`{"sample":"fixture-do-not-export"}`), Revision: 5},
			{Name: "score", Value: json.RawMessage(`{"unexpected":"fixture-do-not-export"}`), Revision: 6},
		}},
	}
	input, err := json.Marshal(nodes)
	if err != nil || !bytes.Contains(input, []byte(private)) {
		t.Fatal("missing private fixture values")
	}
	before := bytes.Clone(input)
	public, err := driverGraph(input)
	if err != nil || !bytes.Equal(input, before) {
		t.Fatalf("driver projection failed or changed source: %v", err)
	}
	result := toolResult("query_graph", public, nil)
	var got []graph.Node
	if result.IsError || len(result.Content) != 1 || strings.Contains(result.Content[0].Text, private) ||
		json.Unmarshal([]byte(result.Content[0].Text), &got) != nil || len(got) != len(nodes) {
		t.Fatal("MCP returned private or missing driver data")
	}
	for i, node := range got {
		if node.ID != nodes[i].ID || len(node.Cells) != len(nodes[i].Cells) || len(node.Attributes) != 0 {
			t.Fatal("unexpected public node metadata")
		}
		for j, cell := range node.Cells {
			source := nodes[i].Cells[j]
			want := `"[redacted]"`
			if cell.Name == "tracing" {
				want = "true"
			}
			if cell.Name != source.Name || cell.Revision != source.Revision || string(cell.Value) != want {
				t.Fatalf("invalid projection of %s.%s", node.Provider, cell.Name)
			}
		}
	}
	if len(got[0].Actions) != 1 || got[0].Actions[0].Schema != nil {
		t.Fatal("action metadata lost or schema disclosed")
	}
	failure := toolResult("query_graph", nil, errors.New("Authorization: Bearer "+private))
	if !failure.IsError || len(failure.Content) != 1 || strings.Contains(failure.Content[0].Text, private) {
		t.Fatal("failed query lost its error flag or returned a credential")
	}
}
