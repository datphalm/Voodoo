package trace

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"voodoo/internal/graph"
	"voodoo/internal/sandbox"
)

const (
	maxEvents  = 8192
	maxPayload = 8 << 10
	maxBytes   = 4 << 20
)

type entry struct {
	event TraceEvent
	hint  *WishTraceHint
	bytes int
}

type Recorder struct {
	target, binding           string
	filter                    TraceFilter
	mu                        sync.Mutex
	ring                      []entry
	first, size, bytes, hints int
	next, dropped             uint64
	done                      chan struct{}
	pageMu                    sync.Mutex
	page                      *capture
}

func New(target string, filter TraceFilter) (*Recorder, error) {
	if filter.Capacity == 0 {
		filter.Capacity = 1024
	}
	if filter.Window == 0 {
		filter.Window = 750 * time.Millisecond
	}
	if filter.Capacity < 1 || filter.Capacity > maxEvents || filter.Window < time.Millisecond || filter.Window > time.Minute || !label(target, 256) {
		return nil, errors.New("trace requires a target, 1..8192 events and a 1ms..1m causal window")
	}
	for _, list := range [][]string{filter.Topics, filter.Sources} {
		if len(list) > 64 {
			return nil, errors.New("too many trace filters")
		}
		for _, pattern := range list {
			if !label(pattern, 128) || strings.Contains(strings.TrimSuffix(pattern, "*"), "*") {
				return nil, errors.New("trace filter expects a name or trailing wildcard")
			}
		}
	}
	filter.Topics, filter.Sources = slices.Clone(filter.Topics), slices.Clone(filter.Sources)
	return &Recorder{target: target, binding: bindingPrefix + rand.Text(), filter: filter, ring: make([]entry, filter.Capacity), done: make(chan struct{})}, nil
}

func label(s string, limit int) bool {
	return s != "" && len(s) <= limit && utf8.ValidString(s) && !strings.ContainsAny(s, "\x00\r\n") && sandbox.Redact(s) == s
}

func match(patterns []string, s string) bool {
	for _, p := range patterns {
		if p == s || strings.HasSuffix(p, "*") && strings.HasPrefix(s, p[:len(p)-1]) {
			return true
		}
	}
	return len(patterns) == 0
}

// No redacted value should become an instruction to publish or write a literal
// "[redacted]". Retain the event metadata when the payload is unsuitable.
func payload(b json.RawMessage) json.RawMessage {
	if len(b) == 0 || len(b) > maxPayload || !utf8.Valid(b) || !json.Valid(b) {
		return nil
	}
	if !bytes.ContainsRune(b, '"') {
		return bytes.Clone(b)
	}
	clean, err := sandbox.RedactJSON(b)
	if err != nil || len(clean) > maxPayload || bytes.Contains(clean, []byte("[redacted]")) {
		return nil
	}
	return clean
}

func (r *Recorder) Record(e TraceEvent) uint64 {
	if e.Source == "bus" && !strings.HasPrefix(e.Topic, "wire.") && !strings.Contains(e.Topic, "*") && strings.TrimSpace(e.Topic) == e.Topic {
		return r.add(e, &WishTraceHint{Action: "bus.publish", Topic: e.Topic})
	}
	return r.add(e, nil)
}

func (r *Recorder) add(e TraceEvent, h *WishTraceHint) uint64 {
	if !match(r.filter.Topics, e.Topic) || !match(r.filter.Sources, e.Source) {
		return 0
	}
	e.At = e.At.UTC()
	valid := label(e.Source, 64) && label(e.Topic, 128) && e.At.Year() >= 0 && e.At.Year() <= 9999 &&
		(e.Node == "" || label(string(e.Node), 512)) &&
		(e.Cell == "" || label(e.Cell, 512)) &&
		(e.Selector == "" || label(e.Selector, 512)) &&
		(e.Fingerprint == "" || label(e.Fingerprint, 512))
	if valid {
		e.Data = payload(e.Data)
	}
	if h != nil {
		if e.Data == nil {
			h = nil
		} else if h.Action == "graph.invoke" {
			h.Args = e.Data
		} else {
			h.Value = e.Data
		}
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	select {
	case <-r.done:
		return 0
	default:
	}
	if !valid {
		r.dropped++
		return 0
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	n := len(r.ring)
	if r.size != 0 && !isInput(&e) {
		prev := &r.ring[(r.first+r.size-1)%n].event
		delta := e.At.Sub(prev.At)
		if delta >= 0 && delta <= min(r.filter.Window, 16*time.Millisecond) &&
			e.Source == prev.Source && e.Topic == prev.Topic && e.Node == prev.Node && e.Cell == prev.Cell &&
			e.Selector == prev.Selector && e.Fingerprint == prev.Fingerprint && bytes.Equal(e.Data, prev.Data) {
			prev.Count++
			return prev.ID
		}
	}
	cost := len(e.Data) + len(e.Source) + len(e.Topic) + len(e.Node) + len(e.Cell) + len(e.Selector) + len(e.Fingerprint)
	if h != nil && len(h.Snapshot) > 0 {
		cost += 1024
	}
	for r.size == n || r.bytes+cost > maxBytes {
		if r.ring[r.first].hint != nil {
			r.hints--
		}
		r.bytes -= r.ring[r.first].bytes
		r.ring[r.first] = entry{}
		r.first = (r.first + 1) % n
		r.size--
		r.dropped++
	}
	r.next++
	e.ID, e.Count = r.next, 1
	if h != nil {
		h.Event = e.ID
		r.hints++
	}
	r.ring[(r.first+r.size)%n] = entry{e, h, cost}
	r.bytes += cost
	r.size++
	return e.ID
}

func (r *Recorder) Listen(ctx context.Context, in <-chan graph.Event) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-r.done:
			return nil
		case e, ok := <-in:
			if !ok {
				return nil
			}
			r.Observe(e)
		}
	}
}

func (r *Recorder) Snapshot() TraceSession {
	r.mu.Lock()
	s := TraceSession{Target: r.target, Dropped: r.dropped, Events: make([]TraceEvent, r.size)}
	if r.hints != 0 {
		s.Hints = make([]WishTraceHint, 0, r.hints)
	}
	size := 0
	for i := range s.Events {
		item := &r.ring[(r.first+i)%len(r.ring)]
		s.Events[i] = item.event
		size += len(item.event.Data)
		if item.hint != nil {
			s.Hints = append(s.Hints, *item.hint)
			size += len(item.hint.Value) + len(item.hint.Args)
		}
	}
	r.mu.Unlock()
	// Entries own immutable payloads. Copy nested data after releasing the
	// ring lock so exporting a full timeline cannot stall concurrent producers.
	// One bounded buffer per export. Cap every slice to keep appends isolated,
	// including when a hint and an event share the same source payload.
	data := make([]byte, size)
	clone := func(src json.RawMessage) json.RawMessage {
		if src == nil {
			return nil
		}
		dst := data[:len(src):len(src)]
		copy(dst, src)
		data = data[len(src):]
		return dst
	}
	for i := range s.Events {
		s.Events[i].Data = clone(s.Events[i].Data)
	}
	for i := range s.Hints {
		h := &s.Hints[i]
		h.Value, h.Args = clone(h.Value), clone(h.Args)
		h.Snapshot = slices.Clone(h.Snapshot)
		if len(h.Snapshot) == 0 {
			continue
		}
		n := &h.Snapshot[0]
		n.Cells = slices.Clone(n.Cells)
		n.Actions = slices.Clone(n.Actions)
		attrs := make(graph.AttributeMap, len(n.Attributes))
		for k, v := range n.Attributes {
			attrs[k] = bytes.Clone(v)
		}
		n.Attributes = attrs
	}
	s.correlate(r.filter.Window)
	return s
}

func isInput(e *TraceEvent) bool {
	return e.Source == "input" || strings.HasPrefix(e.Topic, "input.")
}

// Correlation is a temporal hypothesis. A new input or a gap past the
// initiating event opens a span even in a continuously busy session.
func (s *TraceSession) correlate(window time.Duration) {
	if len(s.Events) == 0 {
		return
	}
	var start, previous time.Time
	var parent uint64
	// Store parent IDs in the output buffer until the second pass consumes
	// them. Zero marks each span boundary, so timestamps are compared once.
	eventIDs := make([]uint64, len(s.Events))
	spanCount := 0
	for i := range s.Events {
		e := &s.Events[i]
		if parent == 0 || isInput(e) || e.At.Before(previous) || e.At.Sub(start) > window {
			spanCount++
			start = e.At
			parent = 0
		}
		eventIDs[i] = parent
		if !(e.Source == "wire" || strings.HasPrefix(e.Topic, "wire.")) || parent == 0 {
			parent = e.ID
		}
		previous = e.At
	}
	s.Spans = make([]CausalSpan, 0, spanCount)
	edges := make([]CausalEdge, 0, len(s.Events)-spanCount)
	evStart, edStart := 0, 0
	for i, from := range eventIDs {
		e := &s.Events[i]
		eventIDs[i] = e.ID
		if from == 0 {
			if len(s.Spans) > 0 {
				last := &s.Spans[len(s.Spans)-1]
				last.Events = eventIDs[evStart:i:i]
				last.Edges = edges[edStart:len(edges):len(edges)]
			}
			s.Spans = append(s.Spans, CausalSpan{Root: e.ID})
			evStart = i
			edStart = len(edges)
			continue
		}
		kind := "observed"
		switch {
		case e.Source == "wire" || strings.HasPrefix(e.Topic, "wire."):
			kind = "wire"
		case e.Source == "bus":
			kind = "bus"
		case e.Node != "" || strings.HasPrefix(e.Topic, "dom.") || strings.HasPrefix(e.Topic, "graph."):
			kind = "state"
		}
		edges = append(edges, CausalEdge{from, e.ID, kind})
	}
	last := &s.Spans[len(s.Spans)-1]
	last.Events = eventIDs[evStart:len(s.Events):len(s.Events)]
	last.Edges = edges[edStart:len(edges):len(edges)]
}

func (s TraceSession) Mermaid() string {
	var out strings.Builder
	// Allow for the usual event label and incoming edge in one allocation.
	out.Grow(64 * len(s.Events))
	var digits [20]byte
	writeID := func(id uint64) {
		out.WriteByte('e')
		out.Write(strconv.AppendUint(digits[:0], id, 10))
	}
	out.WriteString("flowchart LR\n")
	for i := range s.Events {
		e := &s.Events[i]
		out.WriteString("  ")
		writeID(e.ID)
		out.WriteString("[\"")
		out.WriteString(diagramText(e.Source))
		out.WriteString(" · ")
		out.WriteString(diagramText(e.Topic))
		out.WriteString(" ×")
		out.Write(strconv.AppendInt(digits[:0], int64(e.Count), 10))
		out.WriteString("\"]\n")
	}
	for _, span := range s.Spans {
		for _, edge := range span.Edges {
			out.WriteString("  ")
			writeID(edge.From)
			out.WriteString(" -->|")
			out.WriteString(diagramText(edge.Kind))
			out.WriteString("| ")
			writeID(edge.To)
			out.WriteByte('\n')
		}
	}
	return out.String()
}

func diagramText(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '_' || r == '-' {
			return r
		}
		return '_'
	}, s)
}
