package graph

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"strings"
	"unicode"
	"unicode/utf8"
)

type predicate struct{ key, op, value string }
type step struct {
	role   string
	direct bool
	attrs  []predicate
}

var errSelector = errors.New("graph: malformed or excessive selector")

// Filter preserves document order. A provider may map the tag selector to its
// semantic role or export the native element name in the tag attribute.
func Filter(nodes []Node, s Selector) ([]Node, error) {
	groups, err := parseSelector(s.CSS)
	if err != nil {
		return nil, err
	}
	return filter(nodes, s, groups), nil
}

func filter(nodes []Node, s Selector, groups [][]step) []Node {
	if len(groups) == 0 && s.Provider == "" && s.Kind == "" && len(s.Attributes) == 0 {
		return nodes
	}
	if len(groups) == 0 || len(groups) == 1 && len(groups[0]) == 1 {
		var term step
		if len(groups) != 0 {
			term = groups[0][0]
		}
		// Collect small indices instead of growing an array of large Nodes.
		// Only the returned matches need storage beyond this call.
		hits := make([]int, 0, 64)
		for i := range nodes {
			if term.matches(&nodes[i]) && matchesSelector(&nodes[i], s) {
				hits = append(hits, i)
			}
		}
		out := make([]Node, len(hits))
		for j, i := range hits {
			out[j] = nodes[i]
		}
		return out
	}
	var selected map[NodeID]bool
	for _, chain := range groups {
		var prev map[NodeID]bool
		for i, term := range chain {
			if i > 0 {
				if len(prev) == 0 {
					prev = nil
					break
				}
				if !term.direct {
					prev = descendants(nodes, prev)
				}
			}
			var matches map[NodeID]bool
			for j := range nodes {
				n := &nodes[j]
				if (i == 0 || prev[n.Parent]) && term.matches(n) {
					if matches == nil {
						matches = make(map[NodeID]bool, min(len(nodes)-j, 16))
					}
					matches[n.ID] = true
				}
			}
			prev = matches
		}
		if len(prev) == 0 {
			continue
		}
		if selected == nil {
			selected = prev
		} else {
			maps.Copy(selected, prev)
		}
	}
	if len(selected) == 0 {
		return []Node{}
	}
	// Provider and attribute filters can still discard every selected ID.
	out := make([]Node, 0, min(len(selected), 16))
	for i := range nodes {
		if selected[nodes[i].ID] && matchesSelector(&nodes[i], s) {
			out = append(out, nodes[i])
		}
	}
	return out
}

// Memoize ancestor walks. Even a cycle in a third-party snapshot terminates.
func descendants(nodes []Node, matches map[NodeID]bool) map[NodeID]bool {
	parents := make(map[NodeID]NodeID, len(nodes))
	for i := range nodes {
		parents[nodes[i].ID] = nodes[i].Parent
	}
	var path []NodeID
	for id := range parents {
		path = path[:0]
		for id != "" {
			if _, known := matches[id]; known {
				break
			}
			matches[id] = false
			path = append(path, id)
			id = parents[id]
		}
		if matches[id] {
			for _, child := range path {
				matches[child] = true
			}
		}
	}
	return matches
}

func matchesSelector(n *Node, s Selector) bool {
	if s.Provider != "" && n.Provider != s.Provider || s.Kind != "" && n.Kind != s.Kind {
		return false
	}
	if len(s.Attributes) == 0 {
		return true
	}
	for k, v := range s.Attributes {
		actual, ok := n.Attributes[k]
		if !ok || !bytes.Equal(bytes.TrimSpace(actual), bytes.TrimSpace(v)) {
			return false
		}
	}
	return true
}

// Test raw attributes at the point of conversion so temporary strings never
// escape the comparison. Escaped JSON still takes the full decoder path.
func (p predicate) matches(n *Node) bool {
	switch p.key {
	case "name":
		return p.test(n.Name)
	case "role":
		return p.test(n.Role)
	case "provider":
		return p.test(n.Provider)
	case "kind":
		return p.test(string(n.Kind))
	}
	b, ok := n.Attributes[p.key]
	if !ok {
		return p.key == "id" && p.test(string(n.ID))
	}
	if len(b) > 0 && b[0] == '"' {
		if len(b) >= 2 && b[len(b)-1] == '"' && plainJSONString(b[1:len(b)-1]) {
			return p.test(string(b[1 : len(b)-1]))
		}
		var val string
		return json.Unmarshal(b, &val) == nil && p.test(val)
	}
	return p.test(string(b))
}

func plainJSONString(b []byte) bool {
	for _, c := range b {
		if c < 0x20 || c >= 0x80 || c == '"' || c == '\\' {
			return false
		}
	}
	return true
}

func (t step) matches(n *Node) bool {
	if t.role != "" && !strings.EqualFold(t.role, n.Role) {
		if len(n.Attributes) == 0 {
			return false
		}
		tag := predicate{"tag", "fold", t.role}
		if !tag.matches(n) {
			return false
		}
	}
	for _, p := range t.attrs {
		if !p.matches(n) {
			return false
		}
	}
	return true
}

func (p predicate) test(value string) bool {
	switch p.op {
	case "":
		return true
	case "fold":
		return strings.EqualFold(value, p.value)
	case "=":
		return value == p.value
	case "^=":
		return strings.HasPrefix(value, p.value)
	case "$=":
		return strings.HasSuffix(value, p.value)
	case "*=":
		return strings.Contains(value, p.value)
	case "~=":
		// Keep the input local. Passing a temporary string through an
		// iterator makes it escape for every node tested.
		start := 0
		for i, r := range value {
			if !unicode.IsSpace(r) {
				continue
			}
			if start < i && value[start:i] == p.value {
				return true
			}
			start = i + utf8.RuneLen(r)
		}
		return start < len(value) && value[start:] == p.value
	}
	return false
}

func identifier(s string) (string, string) {
	for i, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c >= 128) {
			return s[:i], s[i:]
		}
	}
	return s, ""
}

func trimLeft(s string) string { return strings.TrimLeft(s, " \t\r\n") }

func parseSelector(css string) ([][]step, error) {
	if len(css) > 2048 || !utf8.ValidString(css) {
		return nil, errSelector
	}
	css = strings.TrimSpace(css)
	if css == "" || css == "*" {
		return nil, nil
	}
	var single [1][]step
	groups := single[:0]
	groups = append(groups, make([]step, 0, min(32, 1+strings.Count(css, " "))))
	var direct bool
	for count := 0; ; count++ {
		if count == 32 || css == "" {
			return nil, errSelector
		}
		t := step{direct: direct}
		start := len(css)
		if css[0] == '*' {
			css = css[1:]
		} else {
			t.role, css = identifier(css)
		}
		for len(css) > 0 && strings.ContainsRune(".#[", rune(css[0])) {
			prefix := css[0]
			css = css[1:]
			var p predicate
			if prefix == '[' {
				var err error
				p, css, err = parsePredicate(css)
				if err != nil {
					return nil, err
				}
			} else {
				p.key, p.op = "class", "~="
				if prefix == '#' {
					p.key, p.op = "id", "="
				}
				p.value, css = identifier(css)
				if p.value == "" {
					return nil, errSelector
				}
			}
			t.attrs = append(t.attrs, p)
		}
		if len(css) == start {
			return nil, errSelector
		}
		i := len(groups) - 1
		groups[i] = append(groups[i], t)
		if css == "" {
			return groups, nil
		}
		rest := trimLeft(css)
		direct = false
		switch {
		case strings.HasPrefix(rest, ","):
			groups = append(groups, nil)
			rest = trimLeft(rest[1:])
		case strings.HasPrefix(rest, ">"):
			direct = true
			rest = trimLeft(rest[1:])
		case len(css) == len(rest):
			return nil, errSelector
		}
		css = rest
	}
}

func parsePredicate(s string) (predicate, string, error) {
	var p predicate
	p.key, s = identifier(trimLeft(s))
	if p.key == "" {
		return p, "", errSelector
	}
	s = trimLeft(s)
	if strings.HasPrefix(s, "]") {
		return p, s[1:], nil
	}
	switch {
	case strings.HasPrefix(s, "="):
		p.op, s = "=", s[1:]
	case len(s) >= 2 && s[1] == '=' && strings.ContainsRune("^$*~", rune(s[0])):
		p.op, s = s[:2], s[2:]
	default:
		return p, "", errSelector
	}
	s = trimLeft(s)
	if len(s) == 0 {
		return p, "", errSelector
	}
	if s[0] == '"' || s[0] == '\'' {
		quote := s[0]
		var v strings.Builder
		i := 1
		for ; i < len(s) && s[i] != quote; i++ {
			if s[i] == '\\' {
				i++
				if i == len(s) {
					return p, "", errSelector
				}
			}
			v.WriteByte(s[i])
		}
		if i == len(s) {
			return p, "", errSelector
		}
		p.value, s = v.String(), s[i+1:]
	} else {
		i := strings.IndexAny(s, "] \t\r\n\"'")
		if i <= 0 {
			return p, "", errSelector
		}
		p.value, s = s[:i], s[i:]
	}
	s = trimLeft(s)
	if !strings.HasPrefix(s, "]") {
		return p, "", errSelector
	}
	return p, s[1:], nil
}
