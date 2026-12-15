package diff

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"voodoo/internal/graph"
)

func TestCaptureAllLayers(t *testing.T) {
	var epoch int
	cell := json.RawMessage("9007199254740993")
	src := Sources{
		Graph: func(context.Context) ([]graph.Node, error) {
			return []graph.Node{{ID: "app/a", Role: "document", Name: fmt.Sprint(epoch)}}, nil
		},
		Bus: func(context.Context) ([]graph.Event, error) {
			return []graph.Event{{Sequence: 7, Topic: "document.changed", Data: json.RawMessage(fmt.Sprint(epoch))}}, nil
		},
		VDP: func(context.Context) (map[string]json.RawMessage, error) {
			return map[string]json.RawMessage{"flag": cell}, nil
		},
		Browser: func(context.Context) (Snapshot, error) {
			s := Snapshot{}
			for _, k := range []Layer{Globals, LocalStorage, IndexedDB, WASM} {
				if err := s.Set(k, "doc", []int{4, epoch}); err != nil {
					return nil, err
				}
			}
			return s, nil
		},
	}
	before, err := Capture(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	epoch++
	cell[len(cell)-1] = '4'
	after, err := Capture(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	if string(before[VDP]["flag"]) != "9007199254740993" {
		t.Fatal("raw cell aliased or rounded")
	}
	changes := Compare(before, after)
	if len(changes) != 7 {
		t.Fatalf("%+v", changes)
	}
	got := before.Clone()
	for i, c := range changes {
		if i > 0 && c.Layer <= changes[i-1].Layer {
			t.Fatalf("unstable order %+v", changes)
		}
		got.Apply(c)
	}
	if !reflect.DeepEqual(got, after) {
		t.Fatal("delta does not reconstruct snapshot")
	}
	for _, c := range Compare(after, before) {
		got.Apply(c)
	}
	if !reflect.DeepEqual(got, before) {
		t.Fatal("reverse delta does not reconstruct snapshot")
	}
}

func TestCloneValueIsolation(t *testing.T) {
	original := Snapshot{Globals: {"a": json.RawMessage("1"), "b": json.RawMessage("2")}}
	clone := original.Clone()
	for _, v := range clone[Globals] {
		if len(v) != cap(v) {
			t.Fatal("clone exposes adjacent bytes")
		}
		v[0] = '3'
	}
	if len(Compare(original, clone)) != 2 {
		t.Fatal("clone changed the original")
	}
}

func TestNullDeletionAndLimits(t *testing.T) {
	a := Snapshot{Globals: {"missing": json.RawMessage("null")}}
	b := Snapshot{Globals: {"created": json.RawMessage("null")}}
	delta := Compare(a, b)
	if len(delta) != 2 || delta[0].Before != nil || string(delta[0].After) != "null" || delta[1].After != nil {
		t.Fatal(delta)
	}
	data, err := json.Marshal(delta)
	if err != nil || !bytes.Contains(data, []byte(`"after":null`)) {
		t.Fatalf("%s %v", data, err)
	}
	for _, bad := range []Snapshot{
		{"other": {}}, {Bus: {"": nil}}, {Graph: {"size": json.RawMessage("{")}}, {WASM: {strings.Repeat("x", 4097): json.RawMessage("1")}},
	} {
		if bad.Validate() == nil {
			t.Fatalf("accepted %v", bad)
		}
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Capture(canceled, Sources{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Capture(t.Context(), Sources{Graph: func(context.Context) ([]graph.Node, error) {
		return []graph.Node{{ID: "dup"}, {ID: "dup"}}, nil
	}}); err == nil {
		t.Error("duplicate graph ID accepted")
	}
}

func TestDeepHealSemanticPath(t *testing.T) {
	before := []graph.Node{
		{ID: "r", Role: "document", Name: "Budget", Kind: graph.CDP},
		{ID: "m", Parent: "r", Role: "group", Name: "Invoice", Kind: graph.CDP},
		{ID: "old-save", Parent: "m", Role: "button", Name: "Save", Kind: graph.CDP, Attributes: graph.AttributeMap{"class": json.RawMessage(`"primary-23ad"`)}},
	}
	after := []graph.Node{
		{ID: "app", Role: "document", Name: "Budget", Kind: graph.CDP},
		{ID: "preferences", Parent: "app", Role: "group", Name: "Preferences", Kind: graph.CDP},
		{ID: "wrong", Parent: "preferences", Role: "button", Name: "Save", Kind: graph.CDP},
		{ID: "bill", Parent: "app", Role: "group", Name: "Invoice", Kind: graph.CDP},
		{ID: "wrap", Parent: "bill", Role: "region", Kind: graph.CDP},
		{ID: "b91", Parent: "wrap", Role: "button", Name: "Save", Kind: graph.CDP, Attributes: graph.AttributeMap{"selector": json.RawMessage(`"#b91"`)}},
		{ID: "wrong-kind", Parent: "bill", Role: "button", Name: "Save", Kind: graph.UIA},
	}
	got, err := DeepHeal(before, after, "old-save")
	if err != nil || got.ID != "b91" {
		t.Fatalf("%+v %v", got, err)
	}
	dup := got
	dup.ID = "duplicate"
	if _, err := DeepHeal(before, append(after, dup), "old-save"); !errors.Is(err, ErrAmbiguous) {
		t.Fatal(err)
	}
	if _, err := DeepHeal(before, after[:2], "old-save"); !errors.Is(err, ErrNoMatch) {
		t.Fatal(err)
	}
	after[2].Name, after[5].Name = "Close", "Delete"
	if _, err := DeepHeal(before, after, "old-save"); !errors.Is(err, ErrNoMatch) {
		t.Fatalf("unrelated controls accepted: %v", err)
	}
}

func TestHealJSBundle(t *testing.T) {
	for _, tc := range []struct{ before, after, want string }{
		{`function update(cart, tax) { /* changed } */ const sum = cart.total + tax; return sum * 100; }`,
			`function d(a,b){return a.total-b}var e=function(a,b){var c=a.total+b;return c*100}`, "e"},
		{`const update = (row) => row.items.map(entry => entry.cost * 2);`,
			`let id=x=>x.items.filter(y=>y.cost>1),n=a=>a.items.map(b=>b.cost*2);`, "n"},
		{`class A {update(note){ return note.replace(/[{}]/g, ""); }}`,
			`const x="function nope(s) { return s.replace(/[{}]/g, ''); }"; class B{a(s){return s.replace(/[{}]/g,'')}}`, "a"},
		{`function update(count) {return count * 91 + 10;}`,
			`const a=s=>s*91+10, d=s=>s*53-2;`, "a"},
		{`const update = v => v.state.ready && v.set("mode", "safe");`,
			`// const wrong = v => v.state.ready && v.set("mode", "safe");
         const b=f=>f.state.ready&&f.set('mode','safe')`, "b"},
	} {
		got, err := HealJS(tc.before, tc.after, "update")
		if err != nil || got != tc.want {
			t.Errorf("wanted %s, got %q %v", tc.want, got, err)
		}
	}
	const old = "function f(x){return x*x}"
	if _, err := HealJS(old, "function q(a){return a*a}const t=(z)=>z*z", "f"); !errors.Is(err, ErrAmbiguous) {
		t.Fatal(err)
	}
	for _, bad := range []string{"// function f(x){return x*x}", "/*", "function n(){", "function k(){return 8}", "function g(y){return y/z}", "x = z => (", "function x(){ return '\\"} {
		if _, err := HealJS(old, bad, "f"); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func BenchmarkCompare(b *testing.B) {
	old := Snapshot{}
	for i := 0; i < 1024; i++ {
		if err := old.Set(Globals, fmt.Sprint(i), i); err != nil {
			b.Fatal(err)
		}
	}
	next := old.Clone()
	if err := next.Set(Globals, "400", 0); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	for b.Loop() {
		if len(Compare(old, next)) != 1 {
			b.Fatal("bad delta")
		}
	}
}

func TestCompareLayerGrowth(t *testing.T) {
	all := Snapshot{}
	for i := range 128 {
		if err := all.Set(Globals, fmt.Sprint(i), i); err != nil {
			t.Fatal(err)
		}
	}
	for _, empty := range []Snapshot{nil, {Globals: {}}} {
		for _, pair := range [][2]Snapshot{{empty, all}, {all, empty}} {
			var changes []Change
			if n := testing.AllocsPerRun(20, func() { changes = Compare(pair[0], pair[1]) }); n > 3 {
				t.Fatalf("whole layer delta used %.0f allocations", n)
			}
			if len(changes) != 128 {
				t.Fatalf("got %d changes", len(changes))
			}
			for i, c := range changes {
				if i > 0 && changes[i-1].Key >= c.Key || !bytes.Equal(c.Before, pair[0][Globals][c.Key]) || !bytes.Equal(c.After, pair[1][Globals][c.Key]) {
					t.Fatalf("bad change at %d: %+v", i, c)
				}
			}
		}
	}
}

func BenchmarkCompareAddedLayer(b *testing.B) {
	next := Snapshot{}
	for i := range 1024 {
		if err := next.Set(Globals, fmt.Sprint(i), i); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		if len(Compare(nil, next)) != 1024 {
			b.Fatal("incomplete delta")
		}
	}
}

func TestBrowserSnapshotTransport(t *testing.T) {
	ctx := t.Context()
	raw := json.RawMessage(`["broken!"]`)
	var expr string
	eval := func(_ context.Context, s string) (json.RawMessage, error) { expr = s; return raw, nil }
	b := Browser{Eval: eval, Globals: []string{"app.document", "app.version"}, WASM: []Watch{{"m", 0, 4}, {"m", 4, 4}}}
	if _, err := (Browser{}).Capture(ctx); err == nil {
		t.Fatal("missing eval")
	}
	for _, invalid := range []Browser{
		{Globals: []string{"a.b", "a"}}, {Globals: []string{strings.Repeat("a", 32769)}},
		{IndexedDB: []Store{{"db", "key"}, {"db", "key"}}}, {IndexedDB: make([]Store, 17)},
		{WASM: []Watch{{"m", 1, 0}}}, {WASM: []Watch{{"m", ^uint32(0) - 1, 4}, {"m", ^uint32(0), 8}}},
	} {
		invalid.Eval = eval
		if _, err := invalid.Capture(ctx); err == nil || expr != "" {
			t.Fatal("invalid watch reached browser")
		}
	}
	if _, err := b.Capture(ctx); err == nil {
		t.Fatal("base64")
	}
	for _, s := range []string{"{", "{}", `{"page":{"origin":"test"},"unknown":{}}`, `{"page":{"origin":"test"},"globals":{"n":9007199254740993}}`} {
		enc := base64.StdEncoding.EncodeToString([]byte(s))
		raw, _ = json.Marshal([]string{enc[:2], enc[2:]})
		snap, err := b.Capture(ctx)
		if !strings.Contains(s, "globals") {
			if err == nil {
				t.Fatal("accepted", s)
			}
			continue
		}
		if err != nil || string(snap[Globals]["n"]) != "9007199254740993" {
			t.Fatal(snap, err)
		}
		snap[VDP] = map[string]json.RawMessage{"private-cell": json.RawMessage("45")}
		raw = json.RawMessage("false")
		if b.Restore(ctx, snap) == nil {
			t.Fatal("missing confirmation")
		}
		raw = json.RawMessage("true")
		if err := b.Restore(ctx, snap); err != nil || strings.Contains(expr, "private-cell") || !strings.Contains(expr, "9007199254740993") {
			t.Fatal("restore payload", err)
		}
		for _, invalid := range []json.RawMessage{nil, json.RawMessage(`"` + strings.Repeat("x", 65536) + `"`)} {
			snap[Globals]["n"] = invalid
			if b.Restore(ctx, snap) == nil {
				t.Fatal("accepted bad restore")
			}
		}
	}
	if b.Restore(ctx, Snapshot{}) == nil {
		t.Fatal("missing origin")
	}
	for _, value := range []string{"null", "[]", strings.Repeat(" ", 16385)} {
		raw = json.RawMessage(value)
		if _, err := b.Capture(ctx); err == nil {
			t.Fatal("incomplete snapshot")
		}
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := b.Capture(c); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPartialSnapshotsAreDiscarded(t *testing.T) {
	fail := errors.New("source failed")
	for _, s := range []Sources{
		{Browser: func(context.Context) (Snapshot, error) { return nil, fail }},
		{VDP: func(context.Context) (map[string]json.RawMessage, error) { return nil, fail }},
		{Graph: func(context.Context) ([]graph.Node, error) { return nil, fail }},
		{Bus: func(context.Context) ([]graph.Event, error) { return nil, fail }},
	} {
		if snap, err := Capture(t.Context(), s); snap != nil || !errors.Is(err, fail) {
			t.Fatal(snap, err)
		}
	}
	for _, s := range []Sources{
		{Browser: func(context.Context) (Snapshot, error) { return Snapshot{VDP: {}}, nil }},
		{VDP: func(context.Context) (map[string]json.RawMessage, error) {
			return map[string]json.RawMessage{"bad": nil}, nil
		}},
		{Bus: func(context.Context) ([]graph.Event, error) { return []graph.Event{{Sequence: 1}, {Sequence: 1}}, nil }},
		{Bus: func(context.Context) ([]graph.Event, error) { return []graph.Event{{Data: json.RawMessage("{")}}, nil }},
		{Graph: func(context.Context) ([]graph.Node, error) {
			return []graph.Node{{ID: "x", Attributes: graph.AttributeMap{"x": json.RawMessage("{")}}}, nil
		}},
	} {
		if snap, err := Capture(t.Context(), s); snap != nil || err == nil {
			t.Fatal(snap, err)
		}
	}
	if Snapshot(nil).Set(Graph, "node", 7) == nil {
		t.Fatal("nil snapshot")
	}
}

func TestUnstableAnchors(t *testing.T) {
	nodes := []graph.Node{{ID: "a"}, {ID: "a"}}
	for _, p := range [][2][]graph.Node{{nodes, nil}, {nil, nodes}, {nil, nil}} {
		if _, err := DeepHeal(p[0], p[1], "absent"); err == nil {
			t.Fatal("invalid anchors")
		}
	}
	const f = "function f(x){return x*x+1}"
	for _, src := range []string{"/*", f + f, "function g(x){return x}"} {
		if _, err := HealJS(src, f, "f"); err == nil {
			t.Fatal("invalid source", src)
		}
	}
	a, err := FingerprintJS(f)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := a.Match(map[string]string{"miss": "3", "invalid": "/*", "match": "function h(x){return x*x+1}"}); err != nil || got != "match" {
		t.Fatal(got, err)
	}
}
