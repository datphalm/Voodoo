package coop

import (
	"strings"
	"testing"

	"voodoo/internal/graph"
)

func TestUnavailableDocumentNeverFallsBackToSearchBox(t *testing.T) {
	root := graph.Node{ID: "host", Attributes: graph.AttributeMap{"hwnd": []byte("11")}}
	box := graph.Node{ID: "search", Parent: "host", Role: "edit", Cells: []graph.StateCell{{Name: "value", Writable: true, Value: []byte(`"query"`)}}}
	doc := graph.Node{ID: "doc", Parent: "host", Role: "document", Cells: []graph.StateCell{{Name: "value", Writable: true}}}
	for _, raw := range []string{"", "null", " null ", "[]", "123", `"partial\u0000note"`, `"` + strings.Repeat("Ω", 4097) + `"`, "\"\xff\""} {
		doc.Cells[0].Value = []byte(raw)
		if _, _, err := document([]graph.Node{root, box, doc}, 11); err == nil {
			t.Fatalf("accepted invalid document of %d bytes", len(raw))
		}
	}
	doc.Cells[0].Value = []byte(`""`)
	if ref, value, err := document([]graph.Node{root, box, doc}, 11); err != nil || value != "" || ref.Node != "doc" {
		t.Fatal(ref, value, err)
	}
}
