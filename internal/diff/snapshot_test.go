package diff

import (
	"bytes"
	"context"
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
