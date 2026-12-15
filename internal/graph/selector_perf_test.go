package graph

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
)

func subscriberFixture(t testing.TB, css string) (*subscriber, map[NodeID]Node) {
	t.Helper()
	r := NewRegistry(nil)
	t.Cleanup(func() { r.Close() })
	if _, err := r.Subscribe(t.Context(), Subscription{Selector: Selector{CSS: css, Kind: CDP}}); err != nil {
		t.Fatal(err)
	}
	nodes := make(map[NodeID]Node, 128)
	for i := range 128 {
		id := NodeID(fmt.Sprint(i))
		n := Node{ID: id, Role: "input", Kind: CDP}
		if i%4 == 0 {
			n.Role = "button"
		}
		nodes[id] = n
	}
	for s := range r.subs {
		return s, nodes
	}
	t.Fatal("missing subscription")
	return nil, nil
}

func TestSubscriptionSelectorRefresh(t *testing.T) {
	for _, css := range []string{"*", "button[kind=cdp]", "button, toolbar > input"} {
		t.Run(css, func(t *testing.T) {
			s, nodes := subscriberFixture(t, css)
			s.updateIDs(nodes)
			previous := s.ids
			nodes["0"] = Node{ID: "0", Kind: UIA, Role: "button"}
			nodes["1"] = Node{ID: "1", Kind: CDP, Role: "BUTTON"}
			s.updateIDs(nodes)
			if !previous["0"] || s.ids["0"] || !s.ids["1"] {
				t.Fatal("refresh lost the prior match set or ignored provider and role filters")
			}
			if css == "button[kind=cdp]" {
				if n := testing.AllocsPerRun(50, func() { s.updateIDs(nodes) }); n > 7 {
					t.Fatalf("refresh allocated %.0f times for a single selector", n)
				}
			}
		})
	}
}

func BenchmarkSubscriptionRefresh(b *testing.B) {
	s, nodes := subscriberFixture(b, "button[kind=cdp]")
	b.ReportAllocs()
	for b.Loop() {
		s.updateIDs(nodes)
	}
}

func attributeNodes() []Node {
	nodes := make([]Node, 128)
	for i := range nodes {
		nodes[i] = Node{ID: NodeID(fmt.Sprint(i)), Role: "button",
			Attributes: AttributeMap{"class": json.RawMessage(`"primary active"`), "enabled": json.RawMessage("true")}}
	}
	return nodes
}

func TestAttributeSelector(t *testing.T) {
	nodes := attributeNodes()
	allocs := testing.AllocsPerRun(25, func() {
		hits, err := Filter(nodes, Selector{CSS: ".primary[enabled=true]"})
		if err != nil || len(hits) != len(nodes) || hits[127].ID != "127" {
			t.Fatalf("dense selector returned %d hits, %v", len(hits), err)
		}
	})
	if allocs > 10 {
		t.Fatalf("dense attribute selector used %.0f allocations", allocs)
	}
	// Match whole words, including escaped and multibyte whitespace.
	for _, quoted := range []string{`"  red  blue "`, `"red\tblue\n"`, `"red　blue"`, `"\u0072ed\u2003blue"`, `""`} {
		raw := json.RawMessage(quoted)
		var value string
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		nodes[0].Attributes["class"] = raw
		for _, word := range []string{"", "red", "blue", "re", "red blue"} {
			got, err := Filter(nodes[:1], Selector{CSS: "[class~='" + word + "']"})
			if err != nil || (len(got) == 1) != slices.Contains(strings.Fields(value), word) {
				t.Fatalf("%q in %s returned %d hits, %v", word, raw, len(got), err)
			}
		}
	}
}

func BenchmarkAttributeSelector(b *testing.B) {
	nodes := attributeNodes()
	for css, count := range map[string]int{".primary[enabled=true]": 128, ".absent": 0, "#99": 1} {
		b.Run(css, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				hits, err := Filter(nodes, Selector{CSS: css})
				if err != nil || len(hits) != count {
					b.Fatalf("%d hits for %s, %v", len(hits), css, err)
				}
			}
		})
	}
}
