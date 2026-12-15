package graph

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"
)

func FuzzSelector(f *testing.F) {
	for _, css := range []string{"", "*", "window > group button", ".primary, #ok", "[role=button][name^='Sa']",
		`window [title*="雪"]`, "button > button", "window > > group", "[title='", "\xff",
		strings.Repeat("* ", 33), strings.Repeat("a", 2049)} {
		f.Add(css, byte(0))
	}
	f.Add("group button", byte(1))
	f.Fuzz(func(t *testing.T, css string, flags byte) {
		nodes := []Node{
			{ID: "app", Role: "window", Kind: UIA, Provider: "local"},
			{ID: "tools", Role: "group", Parent: "app", Kind: UIA, Provider: "local"},
			{ID: "ok", Role: "button", Name: "Save", Parent: "tools", Kind: VDP, Provider: "fixture",
				Attributes: AttributeMap{"class": []byte(`"primary large"`), "title": []byte(`"\u96ea"`)}},
			{ID: "exit", Role: "button", Parent: "app", Kind: UIA, Provider: "local"},
		}
		if flags&1 != 0 {
			nodes[1].Parent = "ok" // bounded cyclic snapshot
		}
		if flags&2 != 0 {
			nodes[3].Parent = "missing"
		}
		s := Selector{CSS: css}
		if flags&4 != 0 {
			s.Provider = "fixture"
		}
		if flags&8 != 0 {
			s.Kind = UIA
		}
		got, err := Filter(nodes, s)
		if len(css) > 2048 || !utf8.ValidString(css) {
			if err == nil || got != nil {
				t.Fatal("accepted oversized or invalid UTF-8 selector")
			}
			return
		}
		groups, parseErr := parseSelector(css)
		if parseErr != nil {
			if err == nil || got != nil {
				t.Fatal("malformed selector returned matches")
			}
			return
		}
		// Check the optimized ancestor cache against a fresh, bounded walk
		// per node and step. Apply the provider restriction only at the end.
		parents := make(map[NodeID]NodeID)
		for _, n := range nodes {
			parents[n.ID] = n.Parent
		}
		hits := make(map[NodeID]bool)
		for _, group := range groups {
			var previous map[NodeID]bool
			for i, term := range group {
				next := make(map[NodeID]bool)
				for _, n := range nodes {
					if !term.matches(&n) {
						continue
					}
					if i == 0 {
						next[n.ID] = true
						continue
					}
					id := n.Parent
					for j := 0; id != "" && j < len(nodes); j++ {
						if previous[id] {
							next[n.ID] = true
							break
						}
						if term.direct {
							break
						}
						id = parents[id]
					}
				}
				previous = next
			}
			for id := range previous {
				hits[id] = true
			}
		}
		want := []Node{}
		for _, n := range nodes {
			if (len(groups) == 0 || hits[n.ID]) && (s.Provider == "" || s.Provider == n.Provider) && (s.Kind == "" || s.Kind == n.Kind) {
				want = append(want, n)
			}
		}
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("selector output disagrees with bounded walk: got %v, want %v, error %v", got, want, err)
		}
	})
}
