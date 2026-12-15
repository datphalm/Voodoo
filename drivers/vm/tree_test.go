package main

import (
	"errors"
	"math"
	"slices"
	"strings"
	"testing"

	sdk "voodoo/sdk/vdp/go"
)

func portableTree() object {
	// Children can precede their parents in a snapshot.
	return object{"pid": 42.0, "collections": 0.0, "evidence": object{}, "nodes": []any{
		object{"id": "player", "name": "Player", "parent": "root", "role": "object", "cells": object{"score": 1.0}, "writable": []any{"score"}},
		object{"id": "root", "name": "World", "role": "world", "cells": object{"level": 7.0}, "writable": []any{"level"}},
	}}
}

func TestPortableTreeAndEdits(t *testing.T) {
	tree, err := buildTree(portableTree(), "jvm", true)
	if err != nil {
		t.Fatal(err)
	}
	if tree.root["backend"] != "jvm" || !slices.Contains(tree.nodes[1].Actions, "gc") || tree.root["path"] != "/root" {
		t.Fatal(tree.root)
	}
	score := tree.paths["/root/player/score"]
	a, err := plan(score, 42.0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := plan(tree.paths["/root/level"], 8.0)
	if err != nil {
		t.Fatal(err)
	}
	edits := []edit{a, b}
	if command(edits, true, false) != "batch player score 42 root level 8" || command(edits, true, true) != "batch player score 1 root level 7" || command(edits[:1], false, true) != "set player score 1" {
		t.Fatal(edits)
	}
	if !matches(tree, edits, true) || matches(tree, edits, false) {
		t.Fatal("wrong preimage")
	}
	for i, e := range edits {
		f := tree.fields[e.key]
		f.value = []float64{42, 8}[i]
		tree.fields[e.key] = f
		if matches(tree, edits, false) != (i == 1) {
			t.Fatalf("readback after %d edits", i+1)
		}
	}
	edits[0].path = "/root/other/score"
	if matches(tree, edits, false) {
		t.Fatal("accepted moved field")
	}
	for _, f := range []field{tree.paths["/root/pid"], score} {
		if _, err := plan(f, 0.5); !errors.Is(err, sdk.Invalid) {
			t.Fatal(err)
		}
	}
}

func TestTreeValidation(t *testing.T) {
	for name, change := range map[string]func(object, object){
		"unknown parent":     func(n, r object) { n["parent"] = "missing" },
		"cycle":              func(n, r object) { n["parent"] = "player" },
		"duplicate":          func(n, r object) { n["id"] = "root" },
		"reserved":           func(n, r object) { r["cells"].(object)["pid"] = 42.0 },
		"path":               func(n, r object) { n["cells"].(object)["path"] = "wrong" },
		"duplicate writable": func(n, r object) { n["writable"] = []any{"score", "score"} },
		"missing writable":   func(n, r object) { n["writable"] = []any{"coins"} },
		"fraction":           func(n, r object) { n["cells"].(object)["score"] = 0.1 },
		"invalid name":       func(n, r object) { n["id"] = "player/one" },
	} {
		t.Run(name, func(t *testing.T) {
			data := portableTree()
			rows := data["nodes"].([]any)
			change(rows[0].(object), rows[1].(object))
			if _, err := buildTree(data, "python", true); err == nil {
				t.Fatal("invalid graph accepted")
			}
		})
	}
	if _, err := buildTree(portableTree(), "unity", false); err == nil {
		t.Fatal("accepted missing type evidence")
	}
	data := portableTree()
	data["evidence"] = object{"abiHarness": true, "backend": "unity", "types": object{"player.score": "float32", "root.level": "int32"}}
	got, err := buildTree(data, "unity", false)
	if err != nil || got.paths["/root/player/score"].kind != "float32" || slices.Contains(got.nodes[1].Actions, "gc") {
		t.Fatal(got, err)
	}
}

func TestCanonicalFieldLiterals(t *testing.T) {
	for _, tc := range []struct {
		kind  string
		value any
		want  string
	}{
		{"string", "\x00\n☀", "s000ae29880"}, {"string", "", "s"}, {"bool", false, "false"},
		{"float32", float64(math.MaxFloat32), "3.4028235e+38"},
		{"FVector", []any{1.0, -1.5, 0.0}, "[1,-1.5,0]"},
		{"int32[4]", []any{1.0, 2.0, 3.0, 4.0}, "[1,2,3,4]"}, {"int32[]", []any{}, "[]"},
		{"int32", 2147483648.0, ""}, {"int32", -2147483649.0, ""}, {"int32", 1.5, ""},
		{"float32", math.SmallestNonzeroFloat64, ""}, {"float32", math.NaN(), ""}, {"float32", math.Inf(1), ""},
		{"string", strings.Repeat("x", 257), ""}, {"string", "\xff", ""}, {"bool", "false", ""},
		{"Vector3", []any{0.0, 1.0}, ""}, {"int32[4]", []any{1.0, 2.0, 3.0, 0.1}, ""}, {"int32[]", make([]any, 33), ""},
	} {
		f := field{kind: tc.kind, writable: true}
		if got, ok := f.literal(tc.value); ok != (tc.want != "") || ok && got != tc.want {
			t.Errorf("%s %v got %q, %v", tc.kind, tc.value, got, ok)
		}
		f.writable = false
		if _, ok := f.literal(tc.value); ok {
			t.Error("accepted read-only field")
		}
	}
}
