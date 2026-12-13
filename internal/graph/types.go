package graph

import (
	"context"
	"encoding/json"
)

type NodeID string
type ProviderKind string
type AttributeMap map[string]json.RawMessage

const (
	CDP ProviderKind = "cdp"
	UIA ProviderKind = "uia"
	VDP ProviderKind = "vdp"
)

type Node struct {
	ID         NodeID       `json:"id"`
	Parent     NodeID       `json:"parent,omitempty"`
	Provider   string       `json:"provider"`
	Kind       ProviderKind `json:"kind"`
	Role       string       `json:"role"`
	Name       string       `json:"name"`
	Attributes AttributeMap `json:"attributes,omitempty"`
	Actions    []ActionSpec `json:"actions,omitempty"`
	Cells      []StateCell  `json:"cells,omitempty"`
	Revision   uint64       `json:"revision"`
}

type ActionSpec struct {
	Name       string          `json:"name"`
	Schema     json.RawMessage `json:"schema,omitempty"`
	Reversible bool            `json:"reversible"`
}

type StateCell struct {
	Name     string          `json:"name"`
	Value    json.RawMessage `json:"value"`
	Writable bool            `json:"writable"`
	Revision uint64          `json:"revision"`
}

type Selector struct {
	Provider   string       `json:"provider,omitempty"`
	Kind       ProviderKind `json:"kind,omitempty"`
	CSS        string       `json:"css,omitempty"`
	Attributes AttributeMap `json:"attributes,omitempty"`
}

type CellRef struct {
	Node NodeID `json:"node"`
	Name string `json:"name"`
}

type Write struct {
	Cell     CellRef         `json:"cell"`
	Value    json.RawMessage `json:"value"`
	Expected *uint64         `json:"expected,omitempty"`
}

type Action struct {
	Node NodeID          `json:"node"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type Effect struct {
	Value  json.RawMessage `json:"value,omitempty"`
	UndoID string          `json:"undoId,omitempty"`
}

type GraphDiff struct {
	From    uint64   `json:"from"`
	To      uint64   `json:"to"`
	Added   []Node   `json:"added,omitempty"`
	Updated []Node   `json:"updated,omitempty"`
	Removed []NodeID `json:"removed,omitempty"`
}

type Subscription struct {
	Selector Selector  `json:"selector"`
	Cells    []CellRef `json:"cells,omitempty"`
	Topics   []string  `json:"topics,omitempty"`
}

type Event struct {
	Sequence uint64          `json:"sequence"`
	Topic    string          `json:"topic"`
	Node     NodeID          `json:"node,omitempty"`
	Cell     string          `json:"cell,omitempty"`
	Data     json.RawMessage `json:"data,omitempty"`
	Diff     *GraphDiff      `json:"diff,omitempty"`
}

type GraphProvider interface {
	ID() string
	Kind() ProviderKind
	Query(context.Context, Selector) ([]Node, error)
	Read(context.Context, CellRef) (StateCell, error)
	Write(context.Context, Write) (Effect, error)
	Invoke(context.Context, Action) (Effect, error)
	Subscribe(context.Context, Subscription) (<-chan Event, error)
	Rollback(context.Context, string) error
	Close() error
}
