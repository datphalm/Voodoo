package uia

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"voodoo/internal/graph"
)

func TestProviderPreflight(t *testing.T) {
	for _, opts := range []Options{{AllowWrite: true}, {ReadValues: true}, {Journal: &Journal{}}, {PID: 1, AllowWrite: true, Journal: &Journal{}}, {Limit: -1}, {Limit: 4097}, {Depth: -1}, {Depth: 33}} {
		if p, err := New(t.Context(), opts); p != nil || err == nil {
			t.Fatal(opts, p, err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := New(ctx, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var p Provider
	if _, err := p.Write(ctx, graph.Write{}); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	if _, err := p.Invoke(ctx, graph.Action{Name: "set-value"}); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	if err := p.Rollback(ctx, "1"); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	for _, sub := range []graph.Subscription{{Topics: []string{"other"}}, {Cells: make([]graph.CellRef, 4097)}} {
		if _, err := p.Subscribe(ctx, sub); err == nil {
			t.Fatal("invalid subscription")
		}
	}
}

func TestFilteredDiffOwnsSnapshot(t *testing.T) {
	node := graph.Node{ID: "edit", Role: "input", Revision: 1,
		Attributes: graph.AttributeMap{"enabled": json.RawMessage("true")},
		Actions:    []graph.ActionSpec{{Name: "inspect", Schema: json.RawMessage("{}")}},
		Cells:      []graph.StateCell{{Name: "value", Value: json.RawMessage("1")}, {Name: "name", Value: json.RawMessage(`"a"`)}}}
	w := watch{ctx: t.Context(), cells: map[graph.CellRef]struct{}{{Node: "edit", Name: "value"}: {}, {Node: "edit", Name: "name"}: {}}}
	if _, err := w.update([]graph.Node{node}, 1); err != nil {
		t.Fatal(err)
	}
	node.Revision = 2
	if e, err := w.update([]graph.Node{node}, 2); err != nil || e.Diff != nil {
		t.Fatal(e, err)
	}
	node.Revision = 3
	node.Cells = node.Cells[:1]
	e, err := w.update([]graph.Node{node}, 3)
	if err != nil || e.Diff == nil || e.Diff.From != 1 || e.Diff.To != 3 || len(e.Diff.Updated) != 1 {
		t.Fatal(e, err)
	}
	updated := e.Diff.Updated[0]
	updated.Actions[0].Schema[0] = '!'
	updated.Attributes["enabled"][0] = '!'
	updated.Cells[0].Value[0] = '2'
	if string(node.Actions[0].Schema) != "{}" || string(node.Attributes["enabled"]) != "true" || string(node.Cells[0].Value) != "1" {
		t.Fatal("event aliases provider data")
	}
	if e, err = w.update(nil, 4); err != nil || e.Diff == nil || !slices.Equal(e.Diff.Removed, []graph.NodeID{"edit"}) {
		t.Fatal(e, err)
	}
	if e, err = w.update([]graph.Node{node}, 5); err != nil || e.Diff == nil || len(e.Diff.Added) != 1 {
		t.Fatal(e, err)
	}
}

func TestWatchBackpressureAndCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	w := watch{ctx: ctx, events: make(chan graph.Event, 1)}
	if _, err := w.update([]graph.Node{{ID: "z"}, {ID: "a"}}, 1); err != nil {
		t.Fatal(err)
	}
	if !w.emit(nil, 2) || !w.emit(nil, 3) || w.emit([]graph.Node{{ID: "b"}}, 4) {
		t.Fatal("unexpected queue state")
	}
	e := <-w.events
	if e.Sequence != 2 || e.Topic != "graph.changed" || !slices.Equal(e.Diff.Removed, []graph.NodeID{"a", "z"}) {
		t.Fatal(e)
	}
	cancel()
	if w.emit(nil, 5) || len(w.events) != 0 {
		t.Fatal("emitted after cancellation")
	}
}

func TestAcceptedMutationKeepsReceipt(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := Provider{opts: Options{AllowWrite: true}, ctx: t.Context(), calls: make(chan request)}
	go func() {
		select {
		case req := <-p.calls:
			cancel()
			if req.change == nil || req.change.action.Name != "set-value" || string(req.change.action.Args) != `"hello"` {
				req.reply <- response{err: errors.New("wrong mutation")}
				return
			}
			req.reply <- response{effect: graph.Effect{UndoID: "receipt"}}
		case <-t.Context().Done():
		}
	}()
	got, err := p.Invoke(ctx, graph.Action{Node: "edit", Name: "set-value", Args: json.RawMessage(`{"value":"hello"}`)})
	if err != nil || got.UndoID != "receipt" || ctx.Err() == nil {
		t.Fatal(got, err)
	}
	if _, err = p.Query(ctx, graph.Selector{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
