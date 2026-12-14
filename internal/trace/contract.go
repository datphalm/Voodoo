package trace

import (
	"encoding/json"
	"time"

	"voodoo/internal/graph"
)

type TraceEvent struct {
	ID          uint64          `json:"id"`
	At          time.Time       `json:"at"`
	Source      string          `json:"source"`
	Topic       string          `json:"topic"`
	Node        graph.NodeID    `json:"node,omitempty"`
	Cell        string          `json:"cell,omitempty"`
	Selector    string          `json:"selector,omitempty"`
	Fingerprint string          `json:"fingerprint,omitempty"`
	Data        json.RawMessage `json:"data,omitempty"`
	Count       int             `json:"count,omitempty"`
}

type CausalEdge struct {
	From uint64 `json:"from"`
	To   uint64 `json:"to"`
	Kind string `json:"kind"`
}

type CausalSpan struct {
	Root   uint64       `json:"root"`
	Events []uint64     `json:"events"`
	Edges  []CausalEdge `json:"edges,omitempty"`
}

type TraceSession struct {
	Target  string          `json:"target"`
	Events  []TraceEvent    `json:"events"`
	Spans   []CausalSpan    `json:"spans"`
	Dropped uint64          `json:"dropped"`
	Hints   []WishTraceHint `json:"hints,omitempty"`
}

type TraceFilter struct {
	Sources  []string      `json:"sources,omitempty"`
	Topics   []string      `json:"topics,omitempty"`
	Window   time.Duration `json:"window,omitempty"`
	Capacity int           `json:"capacity,omitempty"`
}

type WishTraceHint struct {
	Event       uint64          `json:"event"`
	Action      string          `json:"action"`
	Selector    string          `json:"selector,omitempty"`
	Fingerprint string          `json:"fingerprint,omitempty"`
	Topic       string          `json:"topic,omitempty"`
	Name        string          `json:"name,omitempty"`
	Value       json.RawMessage `json:"value,omitempty"`
	Args        json.RawMessage `json:"args,omitempty"`
	Snapshot    []graph.Node    `json:"snapshot,omitempty"`
}
