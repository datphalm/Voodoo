package trace

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"voodoo/internal/diff"
	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
)

func recorder(t *testing.T, f TraceFilter) *Recorder {
	t.Helper()
	r, err := New("chrome:isolated", f)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(); err != nil {
			t.Error(err)
		}
	})
	return r
}

func TestCorrelate(t *testing.T) {
	r := recorder(t, TraceFilter{Window: 100 * time.Millisecond})
	base := time.Unix(100, 0)
	push := func(ms int, src, topic string) uint64 {
		return r.Record(TraceEvent{At: base.Add(time.Duration(ms) * time.Millisecond), Source: src, Topic: topic})
	}
	push(0, "cdp", "input.click")
	push(1, "cdp", "dom.changed")
	if id := push(4, "cdp", "dom.changed"); id != 2 {
		t.Fatal(id)
	}
	push(8, "bus", "send")
	push(25, "uia", "graph.write")
	push(40, "wire", "wire.fetch.request")
	push(100, "wire", "wire.protobuf")
	push(101, "vdp", "process.focus")
	push(101, "input", "pressed")
	push(101, "input", "pressed")
	push(90, "cdp", "input.change")
	push(89, "cdp", "reload")
	s := r.Snapshot()
	if len(s.Spans) != 6 || len(s.Events) != 11 || s.Events[1].Count != 2 || s.Dropped != 0 {
		t.Fatalf("unexpected timeline: %+v", s)
	}
	first := s.Spans[0]
	want := []CausalEdge{{1, 2, "state"}, {2, 3, "bus"}, {3, 4, "state"}, {4, 5, "wire"}, {4, 6, "wire"}}
	if first.Root != 1 || !slices.Equal(first.Events, []uint64{1, 2, 3, 4, 5, 6}) || !slices.Equal(first.Edges, want) {
		t.Fatalf("correlation: %+v", first)
	}
	if !strings.Contains(s.Mermaid(), "e4 -->|wire| e6") {
		t.Fatal(s.Mermaid())
	}
	s.Events[0].Topic = `"]-->e2["<script>`
	s.Spans[0].Edges[0].Kind = "|evil\nclassDef"
	if m := s.Mermaid(); strings.Contains(m, "<script>") || strings.Contains(m, "\nclassDef") {
		t.Fatal(m)
	}
}

func TestBoundsAndFilters(t *testing.T) {
	for _, bad := range []TraceFilter{{Window: time.Nanosecond}, {Window: time.Hour}, {Capacity: -1}, {Capacity: maxEvents + 1}, {Topics: make([]string, 65)}, {Sources: []string{"x*y"}}, {Topics: []string{"\r"}}} {
		if _, err := New("a", bad); err == nil {
			t.Error("accepted invalid filter", bad)
		}
	}
	f := TraceFilter{Capacity: 3, Sources: []string{"bus"}, Topics: []string{"cart.*", "pay"}}
	r := recorder(t, f)
	f.Sources[0] = "cdp"
	f.Topics[0] = "other"
	for i := range 1000 {
		id := r.Record(TraceEvent{Source: "bus", Topic: "cart.change", Data: fmt.Appendf(nil, "%d", i)})
		if id != uint64(i+1) {
			t.Fatal("unexpected sequence", id)
		}
	}
	r.Record(TraceEvent{Source: "cdp", Topic: "cart.change"})
	r.Record(TraceEvent{Source: "bus", Topic: "cancel"})
	r.Record(TraceEvent{Source: "bus", Topic: "pay", Node: "a\nb"})
	r.Record(TraceEvent{Source: "bus", Topic: "pay", At: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)})
	s := r.Snapshot()
	if len(s.Events) != 3 || len(s.Hints) != 3 || s.Dropped != 999 || s.Events[0].ID != 998 || string(s.Hints[2].Value) != "999" {
		t.Fatalf("%+v", s)
	}
	if _, err := Compile(t.Context(), s, "", "", 10); err == nil {
		t.Fatal("evicted hint replayed")
	}
	r = recorder(t, TraceFilter{Capacity: 1024})
	b := bytes.Repeat([]byte{' '}, maxPayload)
	b[0] = '2'
	for i := range 1024 {
		r.Record(TraceEvent{At: time.Unix(int64(i), 0), Source: "wire", Topic: "wire.wasm", Data: b})
	}
	if r.bytes > maxBytes || r.dropped == 0 || r.size == 0 {
		t.Fatal(r.bytes, r.dropped, r.size)
	}
}

func TestObserveAndPrivacy(t *testing.T) {
	r := recorder(t, TraceFilter{})
	n := testNode()
	n.Kind = graph.UIA
	for _, d := range []graph.GraphDiff{{}, {Updated: []graph.Node{n}}, {Added: []graph.Node{n}}, {Removed: []graph.NodeID{n.ID}}} {
		r.Observe(graph.Event{Topic: "graph.changed", Diff: &d})
	}
	r.Observe(graph.Event{Topic: "state.changed", Cell: "text", Node: "uia/1", Data: []byte(`"private text"`)})
	r.Observe(graph.Event{Topic: "state.changed", Cell: "volume", Node: "audio/1", Data: []byte(`0.8`)})
	r.Observe(graph.Event{Topic: "wire.wasm", Data: []byte(`{"bytes":122,"base64":"private wire"}`)})
	r.Observe(graph.Event{Topic: "wire.protobuf", Data: []byte(`{"bytes":49}`)})
	r.Observe(graph.Event{Topic: "room.secret", Data: []byte(`{"auth":{"token":"private event"}}`)})
	r.Mutation(n, "graph.write", "text", []byte(`"private note"`))
	r.Record(TraceEvent{Source: "bus", Topic: "invalid", Data: []byte("true true")})
	r.Record(TraceEvent{Source: "bus", Topic: "oversize", Data: bytes.Repeat([]byte{'a'}, maxPayload+1)})
	r.Record(TraceEvent{Source: "bus", Topic: "checkout", Data: []byte(`{"rate":0.25,"total":9007199254740993}`)})
	s := r.Snapshot()
	if len(s.Events) != 12 || len(s.Hints) != 1 {
		t.Fatalf("%+v", s)
	}
	raw, err := json.Marshal(s)
	if err != nil || bytes.Contains(raw, []byte("private")) || !bytes.Contains(raw, []byte("9007199254740993")) {
		t.Fatalf("data redaction: %s %v", raw, err)
	}
	for i, want := range []string{"uia", "uia", "cdp", "uia", "vdp", "wire", "wire", "bus", "uia", "bus", "bus", "bus"} {
		if s.Events[i].Source != want {
			t.Fatalf("%d %s", i, s.Events[i].Source)
		}
	}
	if string(s.Events[5].Data) != `{"bytes":122}` || s.Events[0].Fingerprint == "" {
		t.Fatalf("metadata: %+v", s.Events)
	}
	b, err := Compile(t.Context(), s, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	m, err := modpkg.ParseManifest(b.Manifest)
	if err != nil || m.Mod.Schema != 3 || m.Mod.Targets[0] != "chrome" || m.Rules[0].Action != "bus.publish" || !strings.Contains(m.Rules[0].Args, "9007199254740993") {
		t.Fatalf("bus wish: %s %v", b.Manifest, err)
	}
}

func testNode() graph.Node {
	return graph.Node{ID: "cdp/1", Role: "button", Kind: graph.CDP, Provider: "cdp", Name: "private name",
		Attributes: graph.AttributeMap{"data-testid": []byte(`"send"`), "value": []byte(`"private attribute"`)},
		Cells:      []graph.StateCell{{Name: "text", Value: []byte(`"private old"`), Writable: true}},
		Actions:    []graph.ActionSpec{{Name: "hide", Schema: []byte(`{"private":true}`), Reversible: true}},
	}
}

func TestMixedRefreshAndSparseAnchor(t *testing.T) {
	r := recorder(t, TraceFilter{})
	n := testNode()
	m := graph.Node{ID: "audio/1", Kind: graph.VDP, Provider: "audio", Role: "session", Cells: []graph.StateCell{{Name: "mute", Writable: true}}}
	r.Observe(graph.Event{Topic: "graph.changed", Diff: &graph.GraphDiff{Added: []graph.Node{n, m}, Updated: []graph.Node{n}, Removed: []graph.NodeID{"audio/2", "uia/3"}}})
	s := r.Snapshot()
	if len(s.Events) != 3 || s.Events[0].Source != "cdp" || s.Events[1].Source != "vdp" || s.Events[2].Source != "uia" {
		t.Fatal(s.Events)
	}
	r.Mutation(m, "graph.write", "mute", []byte("true"))
	b, err := json.MarshalIndent(r.Snapshot(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var replay TraceSession
	if err := json.Unmarshal(b, &replay); err != nil {
		t.Fatal(err)
	}
	bundle, err := Compile(t.Context(), replay, "", "", 0)
	if err != nil || !bytes.Contains(bundle.Manifest, []byte(`"vdp"`)) {
		t.Fatalf("sparse VDP replay: %v %v", bundle, err)
	}
}

func TestMutationReplayAndHeal(t *testing.T) {
	r := recorder(t, TraceFilter{})
	n := testNode()
	v := []byte(`"ready"`)
	r.Mutation(n, "graph.write", "text", v)
	r.Mutation(n, "graph.invoke", "hide", nil)
	r.Mutation(n, "graph.invoke", "unknown", nil)
	r.Mutation(n, "graph.write", "read-only", v)
	r.Mutation(n, "invalid", "text", v)
	r.Mutation(graph.Node{}, "graph.write", "title", v)
	v[1] = 'X'
	n.Attributes["data-testid"][1] = 'Y'
	s := r.Snapshot()
	raw, err := json.Marshal(s)
	if err != nil || len(s.Hints) != 2 || len(s.Events) != 4 || bytes.Contains(raw, []byte("private")) {
		t.Fatal(string(raw), err)
	}
	s.Events[0].Data[1] = 'X'
	s.Hints[0].Value[1] = 'X'
	s.Hints[0].Snapshot[0].Cells[0].Writable = false
	s.Hints[0].Snapshot[0].Attributes["data-testid"][1] = 'X'
	s.Hints[1].Snapshot[0].Actions[0].Reversible = false
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	for i, want := range []string{"graph.write", "graph.invoke"} {
		b, err := Compile(t.Context(), s, "action", "app", uint64(i+1))
		if err != nil {
			t.Fatal(err)
		}
		m, err := modpkg.ParseManifest(b.Manifest)
		if err != nil || m.Rules[0].Action != want || m.Rules[0].Selector != `[data-testid="send"]` || m.Mod.Targets[0] != "app" {
			t.Fatalf("unexpected manifest %s %v", b.Manifest, err)
		}
		again, err := Compile(t.Context(), r.Snapshot(), "action", "app", uint64(i+1))
		if err != nil || !bytes.Equal(again.Manifest, b.Manifest) {
			t.Fatalf("mutable snapshot or nondeterministic manifest: %v", err)
		}
	}
	match := testNode()
	match.ID = "cdp/2"
	match.Attributes["data-testid"] = []byte(`"send-new"`)
	b, err := Compile(t.Context(), s, "", "", 1, match)
	if err != nil || !bytes.Contains(b.Manifest, []byte("send-new")) {
		t.Fatalf("live heal: %v %v", b, err)
	}
	other := match
	other.ID = "cdp/3"
	if _, err = Compile(t.Context(), s, "", "", 1, match, other); !errors.Is(err, diff.ErrAmbiguous) {
		t.Error(err)
	}
	other.Provider = "untrusted"
	if _, err = Compile(t.Context(), s, "", "", 1, other); !errors.Is(err, diff.ErrNoMatch) {
		t.Error(err)
	}
	match.Cells[0].Writable = false
	if _, err = Compile(t.Context(), s, "", "", 1, match); err == nil {
		t.Error("healed to read-only")
	}
}

func TestRejectTamperedTrace(t *testing.T) {
	r := recorder(t, TraceFilter{})
	r.Observe(graph.Event{Topic: "update", Data: []byte(`"safe"`)})
	r.Mutation(testNode(), "graph.write", "text", []byte(`"ready"`))
	for i, alter := range []func(*TraceSession){
		func(s *TraceSession) { s.Events = nil },
		func(s *TraceSession) { s.Hints = nil },
		func(s *TraceSession) { s.Hints[0] = s.Hints[1] },
		func(s *TraceSession) { s.Events[0] = s.Events[1] },
		func(s *TraceSession) { s.Hints[1].Action = "eval" },
		func(s *TraceSession) { s.Hints[1].Snapshot[0].ID = "another" },
		func(s *TraceSession) { s.Hints[1].Snapshot[0].Role = "rewritten" },
		func(s *TraceSession) { s.Hints[1].Value = []byte(`"tampered"`) },
		func(s *TraceSession) { s.Hints[1].Snapshot = nil },
		func(s *TraceSession) { s.Hints[1].Selector = "#other" },
		func(s *TraceSession) { s.Hints[1].Fingerprint = "replaced" },
		func(s *TraceSession) { s.Hints[1].Snapshot[0].Cells[0].Writable = false },
		func(s *TraceSession) { s.Hints = s.Hints[:1]; s.Hints[0].Topic = "fake" },
	} {
		s := r.Snapshot()
		alter(&s)
		if _, err := Compile(t.Context(), s, "", "", 0); err == nil {
			t.Errorf("accepted malformed trace %d", i)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Compile(ctx, r.Snapshot(), "", "", 0); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestConcurrentListenAndClose(t *testing.T) {
	r := recorder(t, TraceFilter{Capacity: 64})
	in := make(chan graph.Event, 1)
	in <- graph.Event{Topic: "alive", Data: []byte("true")}
	close(in)
	if err := r.Listen(t.Context(), in); err != nil || len(r.Snapshot().Events) != 1 {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Listen(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() {
		if err := r.Listen(t.Context(), nil); err != nil {
			t.Error(err)
		}
	})
	for range 4 {
		wg.Go(func() {
			for i := range 200 {
				r.Record(TraceEvent{Topic: "probe", Source: "input"})
				if i%17 == 0 {
					s := r.Snapshot()
					if len(s.Events) > 64 {
						t.Error("ring overflow")
					}
				}
			}
		})
		wg.Go(func() {
			if err := r.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if r.Record(TraceEvent{Source: "cdp", Topic: "late"}) != 0 {
		t.Fatal("recorded after close")
	}
}

func BenchmarkTraceRecord(b *testing.B) {
	r, err := New("chrome", TraceFilter{})
	if err != nil {
		b.Fatal(err)
	}
	defer r.Close()
	e := TraceEvent{Source: "cdp", Topic: "input.click", Selector: "#send"}
	b.ReportAllocs()
	for b.Loop() {
		r.Record(e)
	}
}

func FuzzTrace(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5, 0, 0, 1, 1, 3}, `{"rate":1}`)
	f.Add([]byte{255, 0, 0, 3, 2, 1}, "null")
	f.Fuzz(func(t *testing.T, ops []byte, value string) {
		if len(ops) > 256 || len(value) > 512 {
			return
		}
		r := recorder(t, TraceFilter{Capacity: 17, Window: 25 * time.Millisecond})
		clock := time.Unix(1, 0)
		topics := [...]string{"input.click", "graph.write", "wire.ws.sent", "wire.protobuf", "graph.changed", "tick"}
		for _, b := range ops {
			clock = clock.Add(time.Duration(int8(b)>>3) * time.Millisecond)
			e := TraceEvent{At: clock, Source: "cdp", Topic: topics[int(b)%len(topics)]}
			if b%6 == 5 {
				e.Source = "bus"
				e.Data = []byte(value)
			}
			r.Record(e)
		}
		s := r.Snapshot()
		if len(s.Events) > 17 || len(s.Hints) > len(s.Events) {
			t.Fatal("unbounded ring")
		}
		var ids []uint64
		for _, span := range s.Spans {
			if span.Root != span.Events[0] || len(span.Edges)+1 != len(span.Events) {
				t.Fatal("bad span")
			}
			for i, edge := range span.Edges {
				if edge.From >= edge.To || edge.From < span.Root || edge.To != span.Events[i+1] {
					t.Fatal("bad edge")
				}
			}
			ids = append(ids, span.Events...)
		}
		if len(ids) != len(s.Events) {
			t.Fatal("lost event")
		}
		for i, e := range s.Events {
			if e.ID != ids[i] || e.ID != s.Dropped+uint64(i+1) {
				t.Fatal("wrong order")
			}
		}
		raw, err := json.Marshal(s)
		if err != nil || !json.Valid(raw) {
			t.Fatal(err)
		}
	})
}
