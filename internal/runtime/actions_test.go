package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"voodoo/internal/graph"
	rt "voodoo/internal/runtime"
	"voodoo/internal/sandbox"
)

func TestRuleBinaryTransform(t *testing.T) {
	for _, tt := range []struct{ kind, input, predicate, expected string }{
		{"proto", `{"base64":"CCo="}`, `data.format == "protobuf"`, `"value":42`},
		{"wasm", `"AGFzbQEAAAA="`, "", `{`},
	} {
		t.Run(tt.kind, func(t *testing.T) {
			var observed string
			s := stack(t, rt.Host{Publish: func(_ context.Context, topic string, data json.RawMessage) error {
				if topic != "decoded" {
					t.Fatalf("topic %q", topic)
				}
				observed = string(data)
				return nil
			}})
			m := manifest(t, "inspect", 0, "")
			m.Rules = []rt.Rule{{Name: "inspect", Trigger: "bus.binary", Transform: tt.kind, Predicate: tt.predicate, Action: "bus.publish", Args: `{"topic":"decoded"}`}}
			if err := s.Install(t.Context(), m); err != nil {
				t.Fatal(err)
			}
			for _, payload := range []string{`{}`, `null`, `{"base64":"!"}`, `"/w=="`, `""`} {
				if err := s.Dispatch(t.Context(), graph.Event{Topic: "bus.binary", Data: json.RawMessage(payload)}); err == nil {
					t.Errorf("accepted %s", payload)
				}
			}
			if observed != "" {
				t.Fatal("invalid binary triggered publish")
			}
			if err := s.Dispatch(t.Context(), graph.Event{Topic: "bus.binary", Data: json.RawMessage(tt.input)}); err != nil || !strings.Contains(observed, tt.expected) {
				t.Fatalf("%q: %v", observed, err)
			}
			for _, bad := range []rt.Rule{{Trigger: "apply", Transform: tt.kind}, {Trigger: "bus.binary", Transform: "javascript"}} {
				bad.Name = "bad"
				bad.Action = "bus.publish"
				bad.Args = m.Rules[0].Args
				m.Rules = []rt.Rule{bad}
				if rt.Validate(m) == nil {
					t.Fatal("invalid transform accepted")
				}
			}
		})
	}
}

func TestActionPreflightAndScopedLifetime(t *testing.T) {
	for _, tt := range []struct {
		action, good string
		bad          []string
	}{
		{"layer", `{"text":"live"}`, []string{`{}`, `{"text":"x","height":-1}`, `{"text":"x","opacity":0}`}},
		{"ghost", `{"action":"click","x":31,"y":9}`, []string{`{"action":"click","x":-1}`, `{"action":"text"}`, `{"action":"raw"}`}},
		{"shader", `{"canvas":"c1","pass":"crt"}`, []string{`{"pass":"bad"}`, `{"canvas":"c1","pass":"bad"}`}},
		{"uia.action", `{"action":"set-value","node":"uia/id","value":"new"}`, []string{`{"action":"invoke","node":"a"}`, `{"action":"toggle","node":"x","selector":"x"}`, `{"action":"select","selector":"["}`, `{"action":"select","node":"a","value":"x"}`, `{"action":"set-value","node":"a"}`}},
	} {
		t.Run(tt.action, func(t *testing.T) {
			m := manifest(t, "bound", 0, "")
			r := rt.Rule{Name: "one", Action: tt.action, Args: tt.good, Trigger: "bus.fire"}
			m.Rules = []rt.Rule{r}
			if err := rt.Validate(m); !errors.Is(err, sandbox.ErrDenied) {
				t.Fatalf("missing grant: %v", err)
			}
			m.Mod.Capabilities = append(m.Mod.Capabilities, "uia", "ghost", "layer", "shader")
			for _, v := range append(tt.bad, `{"untrusted":true}`, `{bad`) {
				m.Rules[0].Args = v
				if err := rt.Validate(m); err == nil {
					t.Fatalf("accepted %s", v)
				}
			}
			m.Rules[0] = r
			var order strings.Builder
			undo := func(ctx context.Context) error { order.WriteByte('c'); return ctx.Err() }
			handler := rt.Handler{Bind: func(ctx context.Context, id string, rule rt.Rule) (rt.RunAction, rt.Undo, error) {
				if rule != r || id != "bound" {
					t.Fatal("invalid binding")
				}
				order.WriteByte('b')
				return func(ctx context.Context, _ string, _ rt.Rule, _ graph.Event) (rt.Undo, error) {
					order.WriteByte('r')
					return func(context.Context) error { order.WriteByte('u'); return nil }, nil
				}, undo, nil
			}}
			s := stack(t, rt.Host{Actions: map[string]rt.Handler{tt.action: handler}})
			if err := s.Install(t.Context(), m); err != nil {
				t.Fatal(err)
			}
			if err := s.Dispatch(t.Context(), graph.Event{Topic: "bus.fire"}); err != nil {
				t.Fatal(err)
			}
			if err := s.UndoMod("bound"); err != nil || order.String() != "bruc" {
				t.Fatalf("order %s, %v", order.String(), err)
			}
		})
	}
	for _, r := range []rt.Rule{{Action: "layer", Selector: "x"}, {Action: "unknown"}, {Action: "uia.action", Args: `{"action":"toggle","selector":"button"}`}, {Action: "ghost", Args: `{"action":"key","name":"a"}`}} {
		_, err := rt.DecodeAction(r, "x")
		if (err == nil) != (r.Args != "") {
			t.Fatalf("%+v %v", r, err)
		}
	}
}

func TestUIATriggerIgnoresOtherProviders(t *testing.T) {
	g := graph.NewRegistry(nil)
	defer g.Close()
	var got []string
	s := stack(t, rt.Host{Graph: g, Publish: func(_ context.Context, _ string, data json.RawMessage) error {
		got = append(got, string(data))
		return nil
	}})
	m := manifest(t, "ui", 0, `[rules.scope]
trigger="uia.changed"
action="bus.publish"
args='{"topic":"visible"}'
`)
	if err := s.Install(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(t.Context(), graph.Event{Topic: "graph.changed", Diff: &graph.GraphDiff{Updated: []graph.Node{{ID: "cdp/1"}, {ID: "uia/2"}}, Removed: []graph.NodeID{"cdp/3"}}}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !strings.Contains(got[0], "uia/2") {
		t.Fatal(got)
	}
}
