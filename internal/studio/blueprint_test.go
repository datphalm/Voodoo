package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
)

func TestBlueprintCompiler(t *testing.T) {
	spec := Blueprint{ID: "signal", Target: "chrome", Nodes: []Block{
		{ID: "listen", Kind: "trigger", Op: "bus", Value: "source"},
		{ID: "filter", Kind: "transform", Op: "predicate", Value: "data.score >= 10"},
		{ID: "send", Kind: "action", Op: "bus.publish", Args: json.RawMessage(`{"topic":"result"}`)},
		{ID: "edit", Kind: "action", Op: "graph.write", Selector: "#save", Args: json.RawMessage(`{"name":"text","value":"Verified"}`)},
	}, Edges: []Edge{{"listen", "filter"}, {"filter", "send"}, {"filter", "edit"}}}
	data, _ := json.Marshal(spec)
	got, err := CompileBlueprint(data)
	if err != nil {
		t.Fatal(err)
	}
	m, err := modpkg.ParseManifest(got)
	if err != nil || len(m.Rules) != 2 || m.Mod.Schema != 3 || m.Rules[0].Predicate != "data.score >= 10" {
		t.Fatalf("invalid manifest: %s, %v", got, err)
	}
	for _, pair := range [][2]string{{"filter", "listen"}, {"source", "result"}, {"predicate", "fake"}, {"graph.write", "other"}, {`"to":"edit"`, `"to":"filter"`}, {`"from":"listen"`, `"from":"filter"`}, {`"from":"listen"`, `"from":"missing"`}, {`"id":"edit"`, `"id":"send"`}, {`"priority"`, `"unknown"`}} {
		bad := bytes.Replace(data, []byte(pair[0]), []byte(pair[1]), 1)
		if !bytes.Equal(data, bad) {
			if _, err := CompileBlueprint(bad); err == nil {
				t.Errorf("accepted edit %q", pair)
			}
		}
	}
}

func TestBlueprintActionsAndDecoders(t *testing.T) {
	for _, tc := range []struct{ trigger, value, op, args, caps string }{
		{"apply", "", "layer", `{"text":"ready"}`, "layer"},
		{"timer", "250ms", "shader", `{"canvas":"c1","pass":"crt"}`, "dom,shader"},
		{"bus", "select", "uia.action", `{"action":"set-value","selector":"[role=edit]","value":"Ready"}`, "bus,graph,uia"},
		{"uia", "", "ghost", `{"action":"key","name":"Space"}`, "dom,ghost,graph"},
		{"graph", "", "graph.invoke", `{"name":"toggle"}`, "graph"},
		{"vdp", "volume", "bus.publish", `{"topic":"updated"}`, "bus,graph,vdp"},
	} {
		b := Blueprint{Target: "chrome:isolated", ID: "sample", Priority: -3, Nodes: []Block{
			{ID: "source", Kind: "trigger", Op: tc.trigger, Value: tc.value},
			{ID: "effect", Kind: "action", Op: tc.op, Args: json.RawMessage(tc.args)},
		}, Edges: []Edge{{"source", "effect"}}}
		raw, _ := json.Marshal(b)
		source, err := CompileBlueprint(raw)
		if err != nil {
			t.Fatalf("%s: %v", tc.op, err)
		}
		m, err := modpkg.ParseManifest(source)
		if err != nil || strings.Join(m.Mod.Capabilities, ",") != tc.caps || m.Mod.Priority != -3 || !slices.Equal(m.Mod.Targets, []string{"chrome"}) || len(m.Rules) != 1 || m.Rules[0].Args != tc.args {
			t.Fatalf("%s manifest: %s (%v)", tc.op, source, err)
		}
		slices.Reverse(b.Nodes)
		raw, _ = json.Marshal(b)
		if other, err := CompileBlueprint(raw); err != nil || !bytes.Equal(source, other) {
			t.Fatal("compilation depends on block order")
		}
	}
	for op, data := range map[string]string{"proto": `{"base64":"CAI="}`, "wasm": `"AGFzbQEAAAA="`} {
		spec := Blueprint{Target: "local", ID: "decode", Nodes: []Block{
			{ID: "listen", Kind: "trigger", Op: "bus", Value: "bytes"},
			{ID: "decode", Kind: "transform", Op: op},
			{ID: "filter", Kind: "transform", Op: "predicate", Value: `topic == "bus.bytes"`},
			{ID: "forward", Kind: "action", Op: "bus.publish", Args: json.RawMessage(`{"topic":"decoded"}`)},
		}, Edges: []Edge{{"listen", "decode"}, {"decode", "filter"}, {"filter", "forward"}}}
		raw, _ := json.Marshal(spec)
		source, err := CompileBlueprint(raw)
		if err != nil {
			t.Fatal(err)
		}
		m, err := modpkg.ParseManifest(source)
		if err != nil || len(m.Rules) != 1 || m.Rules[0].Transform != op {
			t.Fatalf("%s: %v", source, err)
		}
		var got json.RawMessage
		stack := runtime.New(t.Context(), runtime.Host{Publish: func(_ context.Context, topic string, value json.RawMessage) error {
			if topic != "decoded" {
				t.Fatalf("unexpected topic %s", topic)
			}
			got = value
			return nil
		}})
		if err := stack.Install(t.Context(), m); err != nil {
			t.Fatal(err)
		}
		if err := stack.Dispatch(t.Context(), graph.Event{Topic: "bus.bytes", Data: json.RawMessage(data)}); err != nil || !json.Valid(got) || string(got) == data {
			t.Fatalf("%s output %s: %v", op, got, err)
		}
		if err := stack.UndoMod("decode"); err != nil || stack.Len() != 0 {
			t.Fatalf("undo: %v", err)
		}
		if err := stack.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestRejectUnsafeBlueprint(t *testing.T) {
	for _, raw := range [][]byte{nil, bytes.Repeat([]byte(" "), 256<<10+1), []byte(`{"id": "bad", "unknown":true}`), []byte("{\"id\":\"\xff\"}")} {
		if _, err := CompileBlueprint(raw); err == nil {
			t.Fatal("accepted invalid JSON or limit")
		}
	}
	for i, mutate := range []func(*Blueprint){
		func(b *Blueprint) { b.Edges = append(b.Edges, Edge{"predicate", "predicate"}) },
		func(b *Blueprint) { b.Edges[0].From = "predicate" },
		func(b *Blueprint) { b.Nodes = append(b.Nodes, Block{ID: "spare", Kind: "trigger", Op: "apply"}) },
		func(b *Blueprint) { b.Nodes[1].Value = "" },
		func(b *Blueprint) { b.Nodes[1].Op = "proto"; b.Nodes[1].Value = "" },
		func(b *Blueprint) { b.Nodes[0].Op = "unknown" },
		func(b *Blueprint) { b.Nodes[0].Value = "ignored" },
		func(b *Blueprint) { b.Nodes[0].Args = json.RawMessage(`{}`) },
		func(b *Blueprint) { b.Nodes[1].Value = strings.Repeat("x", 1025) },
		func(b *Blueprint) { b.Nodes[2].Selector = "[" },
		func(b *Blueprint) { b.Nodes[2].Args = json.RawMessage(`[]`) },
		func(b *Blueprint) { b.Nodes[2].Op = "ghost"; b.Nodes[2].Selector = "[role=edit]" },
		func(b *Blueprint) {
			b.Nodes[2].Op = "uia.action"
			b.Nodes[2].Args = json.RawMessage(`{"action":"invoke","node":"uia/unsafe"}`)
		},
		func(b *Blueprint) {
			b.Nodes[2].Op = "shader"
			b.Nodes[2].Args = json.RawMessage(`{"canvas":"c1","pass":"unknown"}`)
		},
		func(b *Blueprint) { b.Nodes[2].ID = "-orphan" },
		func(b *Blueprint) { b.Nodes[2].ID = "send..other"; b.Edges[1].To = "send..other" },
		func(b *Blueprint) { b.ID = "bad\n[drivers.injected]" },
		func(b *Blueprint) { b.Target = "chrome:isolated:isolated" },
		func(b *Blueprint) { b.Edges = make([]Edge, 257) },
		func(b *Blueprint) { b.Nodes = make([]Block, 129) },
	} {
		b := Blueprint{ID: "safe", Target: "chrome", Nodes: []Block{
			{ID: "root", Kind: "trigger", Op: "graph"},
			{ID: "predicate", Kind: "transform", Op: "predicate", Value: "data.enabled == true"},
			{ID: "send", Kind: "action", Op: "bus.publish", Args: json.RawMessage(`{"topic":"safe"}`)},
		}, Edges: []Edge{{"root", "predicate"}, {"predicate", "send"}}}
		mutate(&b)
		raw, _ := json.Marshal(b)
		if _, err := CompileBlueprint(raw); err == nil {
			t.Errorf("case %d accepted: %s", i, raw)
		}
	}
}

func TestImplicitBusCycle(t *testing.T) {
	b := Blueprint{ID: "cycle", Target: "local", Nodes: []Block{
		{ID: "a", Kind: "trigger", Op: "bus", Value: "a"},
		{ID: "b", Kind: "trigger", Op: "bus", Value: "b"},
		{ID: "publishA", Kind: "action", Op: "bus.publish", Args: json.RawMessage(`{"topic":"a"}`)},
		{ID: "publishB", Kind: "action", Op: "bus.publish", Args: json.RawMessage(`{"topic":"b"}`)},
	}, Edges: []Edge{{"a", "publishB"}, {"b", "publishA"}}}
	raw, _ := json.Marshal(b)
	if _, err := CompileBlueprint(raw); err == nil {
		t.Fatal("accepted cyclic bus routing")
	}
	b.Nodes[2].Args = json.RawMessage(`{"topic":"c"}`)
	raw, _ = json.Marshal(b)
	if _, err := CompileBlueprint(raw); err != nil {
		t.Fatal(err)
	}
}
