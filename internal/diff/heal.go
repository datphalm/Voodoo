package diff

import (
	"encoding/json"
	"errors"
	"strings"
	"unicode"

	"voodoo/internal/graph"
)

var (
	ErrNoMatch   = errors.New("no confident structural match")
	ErrAmbiguous = errors.New("ambiguous structural match")
)

func words(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func similarity(a, b string) int {
	if a == "" || b == "" {
		return 0
	}
	if strings.EqualFold(a, b) {
		return 100
	}
	x, y := words(a), words(b)
	if len(x)+len(y) == 0 {
		return 0
	}
	counts := make(map[string]int, len(x))
	for _, word := range x {
		counts[word]++
	}
	n := 0
	for _, word := range y {
		if counts[word] > 0 {
			counts[word]--
			n++
		}
	}
	return 200 * n / (len(x) + len(y))
}

func semanticScore(old, n *graph.Node) int {
	if old == nil || n == nil || !strings.EqualFold(old.Role, n.Role) {
		return 0
	}
	score := 0
	if old.Role != "" {
		score = 18
	}
	score += similarity(old.Name, n.Name) / 2
	for _, key := range []string{"aria-label", "data-testid", "automationId", "title", "placeholder", "text", "name", "type", "tag"} {
		a, b := old.Attributes[key], n.Attributes[key]
		if len(a) == 0 || len(b) == 0 || len(a) > 4096 || len(b) > 4096 {
			continue
		}
		var x, y string
		if json.Unmarshal(a, &x) == nil && json.Unmarshal(b, &y) == nil {
			weight := 30
			if key == "tag" || key == "type" {
				weight = 6
			}
			score += weight * similarity(x, y) / 100
		}
	}
	return min(100, score)
}

func nodeIndex(nodes []graph.Node) (map[graph.NodeID]*graph.Node, error) {
	if len(nodes) > 32768 {
		return nil, errors.New("too many graph nodes")
	}
	index := make(map[graph.NodeID]*graph.Node, len(nodes))
	for i := range nodes {
		n := &nodes[i]
		if n.ID == "" || index[n.ID] != nil || len(n.Name) > 4096 {
			return nil, errors.New("invalid graph node")
		}
		index[n.ID] = n
	}
	return index, nil
}

// DeepHeal ranks the original semantic path rather than volatile IDs and CSS
// class hashes. One newly inserted wrapper per level may be skipped.
func DeepHeal(before, after []graph.Node, oldID graph.NodeID) (graph.Node, error) {
	old, err := nodeIndex(before)
	if err != nil {
		return graph.Node{}, err
	}
	next, err := nodeIndex(after)
	if err != nil {
		return graph.Node{}, err
	}
	anchor := old[oldID]
	if anchor == nil {
		return graph.Node{}, ErrNoMatch
	}
	var match graph.Node
	best, runner := 0, 0
	for i := range after {
		n := &after[i]
		if n.Kind != anchor.Kind || !strings.EqualFold(n.Role, anchor.Role) {
			continue
		}
		own := semanticScore(anchor, n)
		// A matching toolbar alone must not turn a missing "Save" into "Delete".
		if anchor.Name != "" && own < 32 {
			continue
		}
		score := own * 8
		a, b := old[anchor.Parent], next[n.Parent]
		for weight := 4; weight > 0 && a != nil && b != nil; weight /= 2 {
			same := semanticScore(a, b)
			if outer := next[b.Parent]; outer != nil {
				if skip := semanticScore(a, outer) * 9 / 10; skip > same {
					same = skip
					b = outer
				}
			}
			score += same * weight
			a, b = old[a.Parent], next[b.Parent]
		}
		if score > best {
			match = *n
			runner, best = best, score
		} else if score > runner {
			runner = score
		}
	}
	if best < 300 {
		return graph.Node{}, ErrNoMatch
	}
	if best-runner < 40 {
		return graph.Node{}, ErrAmbiguous
	}
	return match, nil
}
