package graph

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func documents() []Node {
	return []Node{
		{ID: "root", Role: "document", Provider: "alpha", Kind: CDP},
		{ID: "root/menu", Parent: "root", Role: "toolbar", Name: "Menu", Provider: "alpha", Kind: CDP},
		{ID: "root/menu/save", Parent: "root/menu", Role: "button", Name: "Save as", Provider: "alpha", Kind: CDP, Attributes: AttributeMap{"id": json.RawMessage("\"save\""), "class": json.RawMessage("\"primary active\""), "enabled": json.RawMessage("true"), "tag": json.RawMessage("\"input\"")}, Cells: []StateCell{{Name: "count", Value: json.RawMessage("0")}}, Actions: []ActionSpec{{Name: "click", Schema: json.RawMessage("{}")}}},
		{ID: "other", Role: "button", Name: "Cancel", Provider: "alpha", Kind: CDP},
	}
}

func TestSelector(t *testing.T) {
	for css, want := range map[string]int{
		"button": 2, "input": 1, ".primary.active": 1, "#save": 1,
		"toolbar > button#save.primary[enabled=true]": 1, "document > button": 0,
		"document button[name='Save as']": 1, "[role=button][provider=alpha][kind=cdp]": 2,
		"button[name^=Sa][name$=' as'][name*=ve]": 1, "[class~=act]": 0,
		"[enabled]": 1, "button, document, #save": 3, "*": 4, "": 4,
	} {
		got, err := Filter(documents(), Selector{CSS: css})
		if err != nil || len(got) != want {
			t.Errorf("%q: %d want %d: %v", css, len(got), want, err)
		}
	}
	for _, css := range []string{"button[", ">button", "a>>b", "button >", "button:bad", "x!", "#", "[a=]", "[x='unclosed]", "x,", "a..b", "[a=foo bar]", strings.Repeat("a ", 40), strings.Repeat("a", 2049)} {
		if _, err := Filter(documents(), Selector{CSS: css}); err == nil {
			t.Errorf("accepted %q", css)
		}
	}
	nodes := documents()
	nodes[0].Parent = nodes[1].ID
	if got, err := Filter(nodes, Selector{CSS: "absent button"}); err != nil || len(got) != 0 {
		t.Fatal(got, err)
	}
	got, err := Filter(nodes, Selector{Kind: CDP, Provider: "alpha", Attributes: AttributeMap{"enabled": json.RawMessage("true")}})
	if err != nil || len(got) != 1 || got[0].Name != "Save as" {
		t.Fatal(got, err)
	}
}

type documentSource struct {
	*Registry
	id         string
	kind       ProviderKind
	nodes      []Node
	stream     chan Event
	subscribed chan struct{}
	block      chan struct{}
}

func newDocument(id string, kind ProviderKind) *documentSource {
	return &documentSource{Registry: NewRegistry(nil), id: id, kind: kind, nodes: documents()}
}

func (p *documentSource) ID() string         { return p.id }
func (p *documentSource) Kind() ProviderKind { return p.kind }

func (p *documentSource) Query(ctx context.Context, q Selector) ([]Node, error) {
	if p.block != nil {
		close(p.block)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	return Filter(p.nodes, q)
}

func (p *documentSource) Subscribe(ctx context.Context, q Subscription) (<-chan Event, error) {
	if p.stream == nil {
		return nil, ErrUnsupported
	}
	if p.subscribed != nil {
		context.AfterFunc(ctx, func() { close(p.subscribed) })
	}
	return p.stream, nil
}

func TestRegistryScopesAndRefresh(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	r := NewRegistry(nil)
	defer r.Close()
	a, b := newDocument("a", CDP), newDocument("b", UIA)
	if err := r.Register(b); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(a); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(a); err == nil {
		t.Fatal("duplicate registration")
	}
	if ids := r.Providers(); !slices.Equal(ids, []string{"a", "b"}) {
		t.Fatal(ids)
	}
	nodes, err := r.Query(ctx, Selector{CSS: "document .active"})
	if err != nil || len(nodes) != 2 || nodes[0].ID != "a/root/menu/save" || nodes[1].Parent != "b/root/menu" || nodes[1].Kind != UIA {
		t.Fatal(nodes, err)
	}
	nodes[0].Attributes["class"][0] = 0
	nodes[0].Cells[0].Value[0] = 1
	nodes[0].Actions[0].Schema[0] = 0
	if string(a.nodes[2].Attributes["class"]) != "\"primary active\"" || string(a.nodes[2].Cells[0].Value) != "0" || string(a.nodes[2].Actions[0].Schema) != "{}" {
		t.Fatal("aliased provider snapshot")
	}
	d, err := r.Refresh(ctx)
	if err != nil || len(d.Added) != 8 || d.From != 0 || d.To != 1 {
		t.Fatal(d, err)
	}
	d.Added[2].Attributes["class"][0] = 0
	if d, err := r.Refresh(ctx); err != nil || d.From != d.To {
		t.Fatal("snapshot alias", d, err)
	}
	events, err := r.Subscribe(ctx, Subscription{Selector: Selector{Kind: UIA, CSS: "document button"}, Topics: []string{"graph.*"}})
	if err != nil {
		t.Fatal(err)
	}
	a.nodes[2].Name = "Save to Cloud"
	b.nodes[2].Name = "Save locally"
	d, err = r.Refresh(ctx)
	if err != nil || len(d.Updated) != 2 || d.From != 1 || d.To != 2 {
		t.Fatal(d, err)
	}
	select {
	case e := <-events:
		if e.Diff == nil || len(e.Diff.Updated) != 1 || e.Diff.Updated[0].Name != "Save locally" {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if err := r.Unregister("b"); err != nil {
		t.Fatal(err)
	}
	select {
	case e := <-events:
		if e.Diff == nil || !slices.Equal(e.Diff.Removed, []NodeID{"b/root/menu/save"}) {
			t.Fatal(e)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := r.Read(ctx, CellRef{Node: "b/other"}); !errors.Is(err, ErrProvider) {
		t.Fatal(err)
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}
	if _, ok := <-events; ok {
		t.Fatal("subscription still live")
	}
	if _, err := r.Query(ctx, Selector{}); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestEventFanoutAndSlowSubscriber(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	bus := make(chan Event, 32)
	r := NewRegistry(func(e Event) { bus <- e })
	defer r.Close()
	p := newDocument("app", CDP)
	p.stream = make(chan Event)
	p.subscribed = make(chan struct{})
	if err := r.Register(p); err != nil {
		t.Fatal(err)
	}
	slow, err := r.Subscribe(ctx, Subscription{})
	if err != nil {
		t.Fatal(err)
	}
	live, err := r.Subscribe(ctx, Subscription{Topics: []string{"document.*"}, Selector: Selector{Provider: "app"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 20 {
		select {
		case p.stream <- Event{Node: "root", Topic: "document.open", Data: json.RawMessage("3")}:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case e := <-live:
			if e.Node != "app/root" || e.Sequence != uint64(i+2) {
				t.Fatal(e)
			}
			e.Data[0] = '4'
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	for i := range 21 {
		select {
		case e := <-bus:
			if i > 0 && string(e.Data) != "3" {
				t.Fatal(e)
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	count := 0
	for {
		select {
		case _, ok := <-slow:
			if !ok {
				if count != 16 {
					t.Fatal("buffered events", count)
				}
				if err := r.Close(); err != nil {
					t.Fatal(err)
				}
				select {
				case <-p.subscribed:
					return
				case <-ctx.Done():
					t.Fatal(ctx.Err())
				}
			}
			count++
		case <-ctx.Done():
			t.Fatal("slow subscriber was not disconnected")
		}
	}
}

func TestCloseCancelsInFlight(t *testing.T) {
	r := NewRegistry(nil)
	p := newDocument("app", CDP)
	p.block = make(chan struct{})
	if err := r.Register(p); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if _, err := r.Query(t.Context(), Selector{}); !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	})
	<-p.block
	for range 4 {
		wg.Go(func() {
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func BenchmarkSelector(b *testing.B) {
	docs := documents()
	s := Selector{CSS: "document > toolbar > button[enabled=true].primary"}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := Filter(docs, s); err != nil {
			b.Fatal(err)
		}
	}
}
