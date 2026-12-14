package studio

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/target"
)

type Blueprint struct {
	ID       string  `json:"id"`
	Target   string  `json:"target"`
	Priority int32   `json:"priority,omitempty"`
	Nodes    []Block `json:"nodes"`
	Edges    []Edge  `json:"edges"`
}

type Block struct {
	ID       string          `json:"id"`
	Kind     string          `json:"kind"`
	Op       string          `json:"op"`
	Value    string          `json:"value,omitempty"`
	Selector string          `json:"selector,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	X        float64         `json:"x,omitempty"`
	Y        float64         `json:"y,omitempty"`
}

type Edge struct {
	From string `json:"from"`
	To   string `json:"to"`
}

func CompileBlueprint(data json.RawMessage) ([]byte, error) {
	return compileBlueprint(data, "")
}

func compileBlueprint(data json.RawMessage, targetID string) ([]byte, error) {
	var spec Blueprint
	if len(data) > 256<<10 || !utf8.Valid(data) || !json.Valid(data) {
		return nil, errors.New("invalid or oversized blueprint")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&spec); err != nil {
		return nil, err
	}
	if targetID != "" && spec.Target != targetID {
		return nil, errors.New("blueprint target differs from the selected session")
	}
	app := strings.TrimSuffix(spec.Target, ":isolated")
	if !graph.ValidProviderID(app) || !graph.ValidProviderID(spec.ID) || len(spec.Nodes) < 2 || len(spec.Nodes) > 128 || len(spec.Edges) > 256 {
		return nil, errors.New("blueprint requires an ID, a target and 2..128 nodes")
	}
	nodes := make(map[string]Block, len(spec.Nodes))
	parent := make(map[string]string)
	for _, n := range spec.Nodes {
		if !graph.ValidProviderID(n.ID) || nodes[n.ID].ID != "" {
			return nil, errors.New("invalid or duplicate node ID")
		}
		if len(n.Op) > 32 || len(n.Value) > 1024 || len(n.Selector) > 2048 || len(n.Args) > 64<<10 {
			return nil, errors.New("block exceeds limits")
		}
		if n.Kind == "action" {
			if n.Value != "" || len(n.Args) == 0 || n.Args[0] != '{' {
				return nil, errors.New("action requires a JSON arguments object")
			}
		} else if n.Selector != "" || len(n.Args) != 0 {
			return nil, errors.New("only actions accept arguments and selectors")
		}
		nodes[n.ID] = n
	}
	for _, e := range spec.Edges {
		if nodes[e.From].ID == "" || nodes[e.To].ID == "" || nodes[e.From].Kind == "action" || nodes[e.To].Kind == "trigger" || parent[e.To] != "" {
			return nil, errors.New("edges require a single, valid upstream node")
		}
		parent[e.To] = e.From
	}
	caps := map[string]bool{}
	used := make(map[string]bool)
	topics := make(map[string][]string)
	var rules strings.Builder
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	// Each action has a unique path to a trigger. Fan-out shares the upstream
	// blocks without expanding the graph into exponentially many paths.
	for _, id := range slices.Sorted(maps.Keys(nodes)) {
		n := nodes[id]
		if n.Kind != "action" {
			continue
		}
		used[id] = true
		switch n.Op {
		case "graph.write", "graph.invoke":
			caps["graph"] = true
		case "bus.publish":
			caps["bus"] = true
		case "uia.action":
			caps["graph"], caps["uia"] = true, true
		case "layer":
			caps["layer"] = true
		case "ghost", "shader":
			caps["dom"], caps[n.Op] = true, true
		default:
			return nil, fmt.Errorf("unsupported action %q", n.Op)
		}
		if n.Selector != "" {
			if n.Op != "bus.publish" && !strings.HasPrefix(n.Op, "graph.") {
				return nil, errors.New("unexpected selector on a host action")
			}
			if _, err := graph.Filter(nil, graph.Selector{CSS: n.Selector}); err != nil {
				return nil, err
			}
		}
		next := parent[id]
		var predicate, transform string
		if p := nodes[next]; p.Kind == "transform" && p.Op == "predicate" {
			if strings.TrimSpace(p.Value) == "" {
				return nil, errors.New("expected non-empty predicate")
			}
			predicate = p.Value
			used[next] = true
			next = parent[next]
		}
		if p := nodes[next]; p.Kind == "transform" {
			if (p.Op != "proto" && p.Op != "wasm") || p.Value != "" {
				return nil, errors.New("expected one binary decoder before any predicate")
			}
			transform = p.Op
			used[next] = true
			next = parent[next]
		}
		root := nodes[next]
		if root.Kind != "trigger" {
			return nil, errors.New("missing trigger or cyclic wiring")
		}
		if transform != "" && root.Op != "bus" && root.Op != "vdp" {
			return nil, errors.New("binary decoders require a bus or VDP payload")
		}
		if strings.TrimSpace(root.Value) != root.Value || strings.ContainsAny(root.Value, "\x00\r\n") || (root.Op == "timer" || root.Op == "bus" || root.Op == "vdp") != (root.Value != "") {
			return nil, errors.New("only bus, timer and VDP triggers require a value")
		}
		used[next] = true
		var trigger string
		switch root.Op {
		case "apply":
			trigger = "apply"
		case "bus":
			trigger = "bus." + root.Value
			caps["bus"] = true
			if n.Op == "bus.publish" {
				var publish struct{ Topic string }
				if err := json.Unmarshal(n.Args, &publish); err != nil {
					return nil, err
				}
				topics[root.Value] = append(topics[root.Value], publish.Topic)
			}
		case "timer":
			trigger = "timer:" + root.Value
		case "graph", "uia":
			trigger = root.Op + ".changed"
			caps["graph"] = true
		case "vdp":
			trigger = "cell:" + root.Value
			caps["vdp"] = true
			caps["graph"] = true
		default:
			return nil, fmt.Errorf("unsupported trigger %q", root.Op)
		}
		fmt.Fprintf(&rules, "\n[rules.%s]\ntrigger = %s\naction = %s\nargs = %s\n", id, quote(trigger), quote(n.Op), quote(string(n.Args)))
		if transform != "" {
			fmt.Fprintf(&rules, "transform = %s\n", quote(transform))
		}
		if predicate != "" {
			fmt.Fprintf(&rules, "predicate = %s\n", quote(predicate))
		}
		if n.Selector != "" {
			fmt.Fprintf(&rules, "selector = %s\n", quote(n.Selector))
		}
	}
	if len(used) != len(nodes) {
		return nil, errors.New("disconnected or cyclic blueprint")
	}
	// Separate visual paths can still form an implicit cycle through the bus.
	visiting := make(map[string]bool)
	var cycle func(string) bool
	cycle = func(topic string) bool {
		if visiting[topic] {
			return true
		}
		visiting[topic] = true
		for _, next := range topics[topic] {
			if cycle(next) {
				return true
			}
		}
		delete(visiting, topic)
		delete(topics, topic)
		return false
	}
	for topic := range topics {
		if cycle(topic) {
			return nil, errors.New("cyclic bus routing")
		}
	}
	list, _ := json.Marshal(slices.Sorted(maps.Keys(caps)))
	manifest := []byte(fmt.Sprintf("[mod]\nid = %s\nversion = %s\nschema = 3\npriority = %d\ntargets = [%s]\ncapabilities = %s\n%s", quote(spec.ID), quote(target.Version), spec.Priority, quote(app), list, rules.String()))
	parsed, err := modpkg.ParseManifest(manifest)
	if err != nil {
		return nil, err
	}
	if err := runtime.Validate(parsed); err != nil {
		return nil, err
	}
	return manifest, nil
}
