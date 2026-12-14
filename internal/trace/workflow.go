package trace

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"voodoo/internal/diff"
	"voodoo/internal/graph"
	"voodoo/internal/wish"
)

func digest(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:12])
}

// Project structural attributes only. Accessible names can include document
// contents, so DeepHeal gets equality of names without exposing their text.
func anchor(n graph.Node) (graph.Node, string, string) {
	a := graph.Node{ID: n.ID, Kind: n.Kind, Provider: n.Provider, Role: n.Role, Attributes: make(graph.AttributeMap)}
	if n.Name != "" {
		a.Name = digest(n.Name)
	}
	for _, key := range []string{"data-testid", "automationId", "id", "tag", "type"} {
		var value string
		if b := n.Attributes[key]; len(b) == 0 || len(b) > 160 || json.Unmarshal(b, &value) != nil || !label(value, 128) || strings.ContainsAny(value, "\"\\\t") {
			continue
		}
		a.Attributes[key], _ = json.Marshal(value)
	}
	selector, fp := identity(a)
	return a, selector, fp
}

func identity(a graph.Node) (string, string) {
	// Graph node IDs and revisions can change across reloads.
	if len(a.Attributes) == 0 {
		a.Attributes = nil
	}
	shape, _ := json.Marshal([]any{a.Kind, a.Provider, a.Role, a.Name, a.Attributes})
	var selector string
	for _, key := range []string{"data-testid", "automationId", "id"} {
		if value := a.Attributes[key]; len(value) != 0 {
			var plain string
			if json.Unmarshal(value, &plain) == nil && label(plain, 128) && !strings.ContainsAny(plain, "\"\\\t") {
				selector = "[" + key + "=\"" + plain + "\"]"
				break
			}
		}
	}
	return selector, digest(string(shape))
}

func provider(id graph.NodeID) string {
	name, _, scoped := strings.Cut(string(id), "/")
	if name == "uia" || name == "cdp" {
		return name
	}
	if scoped {
		return "vdp"
	}
	return "graph"
}

func (r *Recorder) Observe(e graph.Event) {
	event := TraceEvent{Source: "bus", Topic: e.Topic, Node: e.Node, Cell: e.Cell, Data: e.Data}
	switch {
	case e.Diff != nil:
		// A registry refresh can combine several providers. Preserve one
		// anchor and change counts for each rather than retaining cell values.
		type summary struct {
			node    graph.Node
			Added   int `json:"added"`
			Updated int `json:"updated"`
			Removed int `json:"removed"`
		}
		var groups []summary
		group := func(n graph.Node) *summary {
			if n.Kind != graph.UIA && n.Kind != graph.CDP && n.Kind != graph.VDP {
				n.Kind = "graph"
			}
			for i := range groups {
				if groups[i].node.Kind == n.Kind {
					return &groups[i]
				}
			}
			groups = append(groups, summary{node: n})
			return &groups[len(groups)-1]
		}
		for _, n := range e.Diff.Updated {
			group(n).Updated++
		}
		for _, n := range e.Diff.Added {
			group(n).Added++
		}
		for _, id := range e.Diff.Removed {
			group(graph.Node{ID: id, Kind: graph.ProviderKind(provider(id))}).Removed++
		}
		for _, g := range groups {
			n := g.node
			event := TraceEvent{Source: string(n.Kind), Topic: e.Topic, Node: n.ID}
			if n.Provider != "" {
				_, event.Selector, event.Fingerprint = anchor(n)
			}
			event.Data, _ = json.Marshal(g)
			r.Record(event)
		}
		return
	case strings.HasPrefix(e.Topic, "wire."):
		event.Source = "wire"
		var summary struct {
			Bytes int `json:"bytes"`
		}
		event.Data = nil
		if len(e.Data) <= maxPayload && json.Unmarshal(e.Data, &summary) == nil && summary.Bytes >= 0 {
			event.Data, _ = json.Marshal(summary)
		}
	case e.Node != "" || e.Cell != "" || strings.HasPrefix(e.Topic, "graph."):
		event.Source = provider(e.Node)
		// Passive subscriptions may contain a clipboard or text field.
		if bytes.ContainsRune(e.Data, '"') {
			event.Data = nil
		}
	}
	r.Record(event)
}

// Mutation is called only after an explicitly authorized action succeeds.
// A mere observation of a writable cell does not imply permission to replay it.
func (r *Recorder) Mutation(n graph.Node, action, name string, value json.RawMessage) {
	if n.ID == "" || n.Role != "" && !label(n.Role, 128) || !graph.ValidProviderID(n.Provider) || !label(name, 128) {
		return
	}
	a, selector, fp := anchor(n)
	e := TraceEvent{Source: string(n.Kind), Topic: action, Node: n.ID, Cell: name, Selector: selector, Fingerprint: fp}
	switch action {
	case "graph.write":
		for _, c := range n.Cells {
			if c.Name == name && c.Writable {
				a.Cells = []graph.StateCell{{Name: name, Writable: true}}
				break
			}
		}
	case "graph.invoke":
		for _, spec := range n.Actions {
			if spec.Name == name && spec.Reversible {
				a.Actions = []graph.ActionSpec{{Name: name, Reversible: true}}
				break
			}
		}
		if len(value) == 0 {
			value = json.RawMessage("null")
		}
	default:
		return
	}
	if len(a.Cells)+len(a.Actions) == 0 || privateMutation(n, name, value) {
		r.Record(e)
		return
	}
	e.Data = value
	r.add(e, &WishTraceHint{Action: action, Selector: selector, Fingerprint: fp, Name: name, Snapshot: []graph.Node{a}})
}

func privateMutation(n graph.Node, name string, value json.RawMessage) bool {
	return (n.Kind == graph.UIA || n.Provider == "fsclip" || name == "clipboard") && bytes.ContainsRune(value, '"')
}

func rebind(before graph.Node, current []graph.Node) (graph.Node, string, error) {
	if len(current) > 32768 {
		return graph.Node{}, "", errors.New("trace: too many graph nodes")
	}
	candidates := make([]graph.Node, 0, len(current))
	for _, n := range current {
		if n.Provider == before.Provider && n.Kind == before.Kind {
			candidate, _, _ := anchor(n)
			candidates = append(candidates, candidate)
		}
	}
	match, err := diff.DeepHeal([]graph.Node{before}, candidates, before.ID)
	if err != nil {
		return graph.Node{}, "", err
	}
	for _, n := range current {
		if n.ID == match.ID && n.Provider == match.Provider {
			_, selector, _ := anchor(n)
			return n, selector, nil
		}
	}
	return graph.Node{}, "", diff.ErrNoMatch
}

// Compile is offline by default. Supplying a live graph snapshot also checks
// that the original semantic anchor still has one confident, writable match.
func Compile(ctx context.Context, s TraceSession, id, target string, event uint64, current ...graph.Node) (*wish.Bundle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(s.Events) > maxEvents || len(s.Hints) > len(s.Events) || len(s.Hints) == 0 {
		return nil, errors.New("trace has no usable workflow")
	}
	if target == "" {
		target = strings.TrimSuffix(s.Target, ":isolated")
	}
	if id == "" {
		id = "trace-replay"
	}
	if event == 0 {
		// A JSON export may be reordered. Event IDs carry recorder order.
		for _, hint := range s.Hints {
			event = max(event, hint.Event)
		}
	}
	var h *WishTraceHint
	for i := range s.Hints {
		if s.Hints[i].Event == event {
			if h != nil {
				return nil, errors.New("duplicate trace hint")
			}
			h = &s.Hints[i]
		}
	}
	var e *TraceEvent
	for i := range s.Events {
		if s.Events[i].ID == event {
			if e != nil {
				return nil, errors.New("duplicate trace event")
			}
			e = &s.Events[i]
		}
	}
	if h == nil || e == nil || event == 0 || len(e.Data) == 0 || len(e.Data) > maxPayload {
		return nil, errors.New("missing trace event or replay hint")
	}
	// Imported JSON is not necessarily the output of Recorder. Keep its
	// privacy constraints even when both the event and hint were edited.
	if !label(e.Topic, 128) || payload(e.Data) == nil {
		return nil, errors.New("trace event contains unsafe or redacted data")
	}
	spec := wish.Spec{ID: id, Target: target, Action: h.Action, Name: h.Name, Selector: h.Selector, Topic: h.Topic, Value: h.Value, Args: h.Args, Snapshot: h.Snapshot}
	const mismatch = "trace hint differs from its event"
	switch h.Action {
	case "bus.publish":
		if e.Source != "bus" || h.Topic != e.Topic || strings.HasPrefix(e.Topic, "wire.") || !bytes.Equal(h.Value, e.Data) || len(h.Snapshot) != 0 {
			return nil, errors.New(mismatch)
		}
	case "graph.write", "graph.invoke":
		data := h.Value
		if h.Action == "graph.invoke" {
			data = h.Args
		}
		if h.Action != e.Topic || h.Name != e.Cell || !bytes.Equal(e.Data, data) || len(h.Snapshot) != 1 || h.Fingerprint != e.Fingerprint || h.Selector != e.Selector {
			return nil, errors.New(mismatch)
		}
		n := h.Snapshot[0]
		if !graph.ValidProviderID(n.Provider) || !label(h.Name, 128) || privateMutation(n, h.Name, data) {
			return nil, errors.New(mismatch)
		}
		selector, fp := identity(n)
		if n.ID != e.Node || string(n.Kind) != e.Source || n.ID == "" || fp != h.Fingerprint || selector != h.Selector {
			return nil, errors.New(mismatch)
		}
		if current != nil {
			var err error
			n, spec.Selector, err = rebind(n, current)
			if err != nil {
				return nil, err
			}
			spec.Snapshot = []graph.Node{n}
		}
	default:
		return nil, errors.New("unsupported trace action")
	}
	return wish.Compile(ctx, spec, nil)
}
