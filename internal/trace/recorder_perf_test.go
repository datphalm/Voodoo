package trace

import (
	"encoding/json"
	"fmt"
	"slices"
	"testing"
	"time"
)

func busRecorder(t testing.TB) *Recorder {
	t.Helper()
	r, err := New("bench", TraceFilter{Capacity: 96})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { r.Close() })
	for i := range 192 {
		r.Record(TraceEvent{At: time.Unix(int64(i), 0), Source: "bus", Topic: "cart.change", Data: fmt.Appendf(nil, "%d", i)})
	}
	return r
}

func TestSnapshotAfterHintEviction(t *testing.T) {
	r := busRecorder(t)
	if n := testing.AllocsPerRun(25, func() { r.Snapshot() }); n > 7 {
		t.Fatalf("snapshot allocated %.0f times for 96 payloads", n)
	}
	s := r.Snapshot()
	if len(s.Hints) != 96 || s.Hints[0].Event != 97 || s.Hints[95].Event != 192 {
		t.Fatal("dropped or reordered hints")
	}
	s.Events[0].Data[0] = 'x'
	s.Hints[1].Value[0] = 'y'
	if string(s.Hints[0].Value) != "96" || string(s.Events[1].Data) != "97" {
		t.Fatal("snapshot data aliases its hints")
	}
	s.Events[0].Data = append(s.Events[0].Data, 'z')
	if string(s.Events[1].Data) != "97" {
		t.Fatal("appending to a payload corrupted the next event")
	}
	for i := range 96 {
		r.Record(TraceEvent{At: time.Unix(int64(i), 0), Source: "wire", Topic: "wire.fetch"})
	}
	if s := r.Snapshot(); s.Hints != nil {
		t.Fatalf("retained hints after eviction: %v", s.Hints)
	}
}

func TestWireSpanBoundaries(t *testing.T) {
	r := recorder(t, TraceFilter{Window: time.Second})
	for i, topic := range []string{"wire.fetch", "wire.send", "cart.update", "wire.fetch", "input.click", "wire.send"} {
		r.Record(TraceEvent{At: time.Unix(1, int64(i)), Source: "bus", Topic: topic, Data: json.RawMessage("1")})
	}
	s := r.Snapshot()
	if len(s.Spans) != 2 ||
		!slices.Equal(s.Spans[0].Edges, []CausalEdge{{1, 2, "wire"}, {1, 3, "bus"}, {3, 4, "wire"}}) ||
		!slices.Equal(s.Spans[1].Edges, []CausalEdge{{5, 6, "wire"}}) {
		t.Fatal(s.Spans)
	}
	s.Spans[0].Events = append(s.Spans[0].Events, 99)
	s.Spans[0].Edges = append(s.Spans[0].Edges, CausalEdge{})
	if s.Spans[1].Events[0] != 5 || s.Spans[1].Edges[0].From != 5 {
		t.Fatal("appending to a span overwrote a sibling")
	}
}

func BenchmarkTraceHints(b *testing.B) {
	r := busRecorder(b)
	b.ReportAllocs()
	for b.Loop() {
		r.Snapshot()
	}
}
