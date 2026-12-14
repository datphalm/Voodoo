package graph

import (
	"fmt"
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
