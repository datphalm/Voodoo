package main

import (
	"encoding/hex"
	"errors"
	"math"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	kit "voodoo/drivers/internal/driverkit"
)

type key struct{ node, name string }
type field struct {
	key
	path, kind string
	value      any
	writable   bool
}

type tree struct {
	root   object
	nodes  []kit.Node
	fields map[key]field
	paths  map[string]field
}

func identifier(s string) bool {
	if len(s) == 0 || len(s) > 128 {
		return false
	}
	for _, c := range s {
		if c != '_' && (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// Only fixture-declared writable types can reach the private line protocol.
// Binary32, including each vector component, must round-trip after a write.
func (f field) literal(v any) (string, bool) {
	if !f.writable {
		return "", false
	}
	switch f.kind {
	case "string":
		s, ok := v.(string)
		if !ok || len(s) > 256 || !utf8.ValidString(s) {
			return "", false
		}
		// One token even for an empty string, a NUL or a line break.
		return "s" + hex.EncodeToString([]byte(s)), true
	case "FVector", "Vector3", "int32[4]", "int32[]":
		items, ok := v.([]any)
		if !ok || len(items) > 32 {
			return "", false
		}
		elem := "int32"
		switch f.kind {
		case "FVector", "Vector3":
			if len(items) != 3 {
				return "", false
			}
			elem = "float32"
		case "int32[4]":
			if len(items) != 4 {
				return "", false
			}
		}
		var b strings.Builder
		b.WriteByte('[')
		for i, item := range items {
			text, valid := numberLiteral(elem, item)
			if !valid {
				return "", false
			}
			if i != 0 {
				b.WriteByte(',')
			}
			b.WriteString(text)
		}
		b.WriteByte(']')
		return b.String(), true
	case "bool":
		b, ok := v.(bool)
		return strconv.FormatBool(b), ok
	}
	return numberLiteral(f.kind, v)
}

func numberLiteral(kind string, v any) (string, bool) {
	switch kind {
	case "float32":
		x, ok := v.(float64)
		// A shortest round-tripping decimal for MaxFloat32 is fractionally
		// larger than the exact value. Judge the converted float, including underflow.
		if !ok || math.IsInf(float64(float32(x)), 0) || math.IsNaN(x) || x != 0 && float32(x) == 0 {
			return "", false
		}
		return strconv.FormatFloat(x, 'g', -1, 32), true
	case "int32":
		x, ok := v.(float64)
		if !ok || x < math.MinInt32 || x > math.MaxInt32 || math.Trunc(x) != x {
			return "", false
		}
		return strconv.FormatInt(int64(x), 10), true
	}
	return "", false
}

func cellType(v any) string {
	switch v.(type) {
	case bool:
		return "bool"
	case float64:
		return "int32"
	case string:
		return "string"
	default:
		return "json"
	}
}

// Rebuild path indexes from the fixture's live parent links. A malformed
// parent, cycle or duplicate makes the whole observation unusable.
func buildTree(reply object, backend string, managed bool) (*tree, error) {
	invalid := errors.New("malformed VM object graph")
	raw, ok := reply["nodes"].([]any)
	if !ok || len(raw) == 0 || len(raw) > 1024 {
		return nil, invalid
	}
	t := &tree{fields: map[key]field{}, paths: map[string]field{}}
	index := map[string]int{}
	for _, item := range raw {
		row, _ := item.(object)
		id, _ := row["id"].(string)
		parent, _ := row["parent"].(string)
		name, _ := row["name"].(string)
		role, _ := row["role"].(string)
		cells, _ := row["cells"].(object)
		_, duplicate := index[id]
		if !identifier(id) || duplicate || name == "" || role == "" || cells == nil || (id == "root") != (parent == "") {
			return nil, invalid
		}
		n := kit.Node{ID: id, Parent: parent, Role: role, Name: name, Cells: cells}
		if names, present := row["writable"]; present {
			writable, ok := names.([]any)
			if !ok {
				return nil, invalid
			}
			for _, entry := range writable {
				k, _ := entry.(string)
				if _, found := cells[k]; !found || !identifier(k) || slices.Contains(n.Writable, k) {
					return nil, invalid
				}
				n.Writable = append(n.Writable, k)
			}
		}
		if id == "root" {
			if _, ok := reply["evidence"].(object); !ok {
				return nil, invalid
			}
			if _, ok := reply["collections"].(float64); !ok {
				return nil, invalid
			}
			for k, v := range (object{"backend": backend, "collections": reply["collections"], "evidence": reply["evidence"], "pid": reply["pid"]}) {
				if _, present := cells[k]; present {
					return nil, invalid
				}
				cells[k] = v
			}
			n.Actions = []string{"lookup", "recipe.export", "recipe.apply", "batch"}
			n.Reversible = []string{"recipe.apply", "batch"}
			if managed {
				n.Actions = append(n.Actions, "gc")
			}
			t.root = cells
		}
		index[id] = len(t.nodes)
		t.nodes = append(t.nodes, n)
	}
	if t.root == nil {
		return nil, invalid
	}
	evidence := t.root["evidence"].(object)
	types, _ := evidence["types"].(object)
	if !managed && (evidence["abiHarness"] != true || evidence["backend"] != backend || len(types) == 0) {
		return nil, invalid
	}
	for _, n := range t.nodes {
		path := "/" + n.ID
		for parent := n.Parent; parent != ""; {
			i, exists := index[parent]
			if !exists || len(path) > 384 {
				return nil, invalid
			}
			path = "/" + parent + path
			parent = t.nodes[i].Parent
		}
		if _, present := n.Cells["path"]; present {
			return nil, invalid
		}
		n.Cells["path"] = path
		for k, v := range n.Cells {
			if !identifier(k) {
				return nil, invalid
			}
			f := field{key: key{n.ID, k}, path: path + "/" + k, kind: cellType(v), value: v, writable: slices.Contains(n.Writable, k)}
			if f.writable {
				if managed {
					if f.kind != "int32" {
						return nil, invalid
					}
				} else {
					// The engine harness verifies the reflected offset and type against
					// the C++ storage before admitting a member into this table.
					f.kind, _ = types[n.ID+"."+k].(string)
				}
				if _, ok := f.literal(v); !ok {
					return nil, invalid
				}
			}
			t.fields[f.key] = f
			t.paths[f.path] = f
		}
	}
	return t, nil
}
