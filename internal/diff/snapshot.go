package diff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"voodoo/internal/graph"
)

type Layer string

const (
	Graph        Layer = "graph"
	Globals      Layer = "globals"
	LocalStorage Layer = "localStorage"
	IndexedDB    Layer = "indexedDB"
	WASM         Layer = "wasm"
	VDP          Layer = "vdp"
	Bus          Layer = "bus"
	Page         Layer = "page"
	maxEntries         = 32768
	maxBytes           = 8 << 20
)

var errSize = errors.New("snapshot exceeds size limit")

// A missing key and a present JSON null are distinct. Raw values retain integer
// precision, provider-specific fields and the original order of object keys.
type Snapshot map[Layer]map[string]json.RawMessage

type Change struct {
	Layer  Layer           `json:"layer"`
	Key    string          `json:"key"`
	Before json.RawMessage `json:"before,omitempty"`
	After  json.RawMessage `json:"after,omitempty"`
}

type Sources struct {
	Graph   func(context.Context) ([]graph.Node, error)
	Browser func(context.Context) (Snapshot, error)
	VDP     func(context.Context) (map[string]json.RawMessage, error)
	Bus     func(context.Context) ([]graph.Event, error)
}

func Capture(ctx context.Context, sources Sources) (Snapshot, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s := Snapshot{}
	if sources.Browser != nil {
		b, err := sources.Browser(ctx)
		if err != nil {
			return nil, fmt.Errorf("browser snapshot: %w", err)
		}
		for layer, values := range b {
			if layer == Graph || layer == VDP || layer == Bus {
				return nil, fmt.Errorf("unexpected browser layer %q", layer)
			}
			s[layer] = values
		}
	}
	if sources.VDP != nil {
		cells, err := sources.VDP(ctx)
		if err != nil {
			return nil, fmt.Errorf("VDP snapshot: %w", err)
		}
		s[VDP] = cells
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	s = s.Clone()
	size := 0
	add := func(layer Layer, key string, value any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := s.Set(layer, key, value); err != nil {
			return err
		}
		size += len(key) + len(s[layer][key])
		if size > maxBytes {
			return errSize
		}
		return nil
	}
	if sources.Graph != nil {
		nodes, err := sources.Graph(ctx)
		if err != nil {
			return nil, fmt.Errorf("graph snapshot: %w", err)
		}
		if len(nodes) > maxEntries {
			return nil, errSize
		}
		for i := range nodes {
			id := string(nodes[i].ID)
			if id == "" || s[Graph][id] != nil {
				return nil, fmt.Errorf("missing or duplicate node ID %q", id)
			}
			if err := add(Graph, id, &nodes[i]); err != nil {
				return nil, err
			}
		}
	}
	if sources.Bus != nil {
		events, err := sources.Bus(ctx)
		if err != nil {
			return nil, fmt.Errorf("bus snapshot: %w", err)
		}
		if len(events) > maxEntries {
			return nil, errSize
		}
		for i := range events {
			key := strconv.FormatUint(events[i].Sequence, 10)
			if events[i].Sequence == 0 {
				key = "index/" + strconv.Itoa(i)
			}
			if s[Bus][key] != nil {
				return nil, fmt.Errorf("duplicate bus sequence %s", key)
			}
			if err := add(Bus, key, &events[i]); err != nil {
				return nil, err
			}
		}
	}
	if err := s.Validate(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s Snapshot) Validate() error {
	size, count := 0, 0
	for layer, values := range s {
		switch layer {
		case Graph, Globals, LocalStorage, IndexedDB, WASM, VDP, Bus, Page:
		default:
			return fmt.Errorf("unknown snapshot layer %q", layer)
		}
		for k, v := range values {
			count++
			size += len(k) + len(v)
			if count > maxEntries || size > maxBytes || len(k) > 4096 {
				return errSize
			}
			if !utf8.ValidString(k) || !utf8.Valid(v) || !json.Valid(v) {
				return fmt.Errorf("invalid %s snapshot entry %q", layer, k)
			}
		}
	}
	return nil
}

func (s Snapshot) Clone() Snapshot {
	out := make(Snapshot, len(s))
	for layer, values := range s {
		if len(values) == 0 {
			continue
		}
		// Share one allocation per layer. Cap each span so appending to a
		// cloned value cannot overwrite the next entry.
		size := 0
		for _, v := range values {
			size += len(v)
		}
		data := make([]byte, 0, size)
		m := make(map[string]json.RawMessage, len(values))
		for k, v := range values {
			start := len(data)
			data = append(data, v...)
			m[k] = data[start:len(data):len(data)]
		}
		out[layer] = m
	}
	return out
}

func (s Snapshot) Set(layer Layer, key string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("capture %s %q: %w", layer, key, err)
	}
	if s == nil {
		return errors.New("nil snapshot")
	}
	s.Apply(Change{Layer: layer, Key: key, After: data})
	return nil
}

// Apply replays one ordered delta. Its bytes belong to the immutable snapshot.
func (s Snapshot) Apply(c Change) {
	if c.After == nil {
		delete(s[c.Layer], c.Key)
		if len(s[c.Layer]) == 0 {
			delete(s, c.Layer)
		}
		return
	}
	if s[c.Layer] == nil {
		s[c.Layer] = make(map[string]json.RawMessage)
	}
	s[c.Layer][c.Key] = c.After
}

// Reserve pre-sizes a layer map when the root delta count is known.
func (s Snapshot) Reserve(layer Layer, n int) {
	if s[layer] == nil && n > 0 {
		s[layer] = make(map[string]json.RawMessage, n)
	}
}

// Compare borrows immutable input values. Changes are ordered by layer and key.
func Compare(a, b Snapshot) []Change {
	var changes []Change
	for layer, values := range a {
		next := b[layer]
		// A size decrease guarantees removals even before the key walk.
		if len(values) > len(next) {
			changes = slices.Grow(changes, len(values)-len(next))
		}
		common := 0
		for key, before := range values {
			after, ok := next[key]
			if ok {
				common++
			}
			if !bytes.Equal(before, after) {
				changes = append(changes, Change{layer, key, before, after})
			}
		}
		if common < len(next) {
			changes = slices.Grow(changes, len(next)-common)
			for key, after := range next {
				if _, ok := values[key]; !ok {
					changes = append(changes, Change{layer, key, nil, after})
				}
			}
		}
	}
	for layer, values := range b {
		if _, ok := a[layer]; ok {
			continue
		}
		changes = slices.Grow(changes, len(values))
		for key, after := range values {
			changes = append(changes, Change{layer, key, nil, after})
		}
	}
	if len(changes) == 0 {
		return []Change{}
	}
	slices.SortFunc(changes, func(a, b Change) int {
		if a.Layer != b.Layer {
			return strings.Compare(string(a.Layer), string(b.Layer))
		}
		return strings.Compare(a.Key, b.Key)
	})
	return changes
}
