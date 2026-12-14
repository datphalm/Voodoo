package runtime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/sandbox"
)

type reaction struct {
	Rule
	every time.Duration
	when  condition
	args  struct {
		Topic  string          `json:"topic"`
		Data   json.RawMessage `json:"data"`
		Driver string          `json:"driver"`
		Node   graph.NodeID    `json:"node"`
		Name   string          `json:"name"`
		Args   json.RawMessage `json:"args"`
		Value  json.RawMessage `json:"value"`
	}
	custom Handler
}

// These actions acquire resources for the lifetime of a package. Their
// capabilities must be checked during preflight as well as at installation.
var resourceCaps = map[string][]string{
	"room.sync":      {"graph", "uia", "layer", "room", "relay"},
	"shader.install": {"dom", "shader"},
	"uia.attach":     {"graph"},
	"branch.start":   {"state", "graph"},
	"replay.serve":   {"net:127.0.0.1"},
	"graft.attach":   {"layer"},
	"relay.serve":    {"room", "relay"},
}

var reactiveCaps = map[string][]string{
	"bus.deliver": {"dom", "bus"},
	"uia.action":  {"graph", "uia"},
	"layer":       {"layer"},
	"ghost":       {"dom", "ghost"},
	"shader":      {"dom", "shader"},
}

func Validate(m Manifest) error {
	_, err := compileMod(m, nil)
	return err
}

func compileMod(manifest Manifest, host *Host) (*installed, error) {
	meta := manifest.Mod
	if meta.ID == "" || len(meta.ID) > 64 || len(manifest.Rules) > 128 || len(manifest.Drivers) > 16 || len(manifest.Intercepts) > 64 {
		return nil, errors.New("invalid mod ID or manifest limits")
	}
	gate, err := sandbox.NewGate(meta.Schema, meta.Capabilities)
	if err != nil {
		return nil, err
	}
	m := &installed{meta: copyMeta(meta), gate: gate, drivers: make(map[string]graph.GraphProvider)}
	if err = m.compileIntercepts(manifest.Intercepts); err != nil {
		return nil, err
	}
	if meta.Schema == 0 {
		if len(manifest.Drivers) > 0 || len(manifest.Rules) > 0 || manifest.Layer != nil || manifest.Expose != nil || manifest.Lock != nil || meta.Priority != 0 {
			return nil, errors.New("v0.3 features require schema 3")
		}
		return m, nil
	}
	for _, op := range []struct {
		cap    string
		needed bool
	}{
		{"dom", meta.Entry != ""},
		{"vdp", len(manifest.Drivers) > 0},
		{"graph", manifest.Expose != nil},
		{"bus", manifest.Expose != nil && (len(manifest.Expose.Topics) > 0 || slices.Contains(manifest.Expose.Actions, "bus.publish") || slices.Contains(manifest.Expose.Actions, "*"))},
		{"layer", manifest.Layer != nil},
	} {
		if op.needed {
			if err := gate.Require(op.cap); err != nil {
				return nil, err
			}
		}
	}
	if len(manifest.Drivers) > 0 && host != nil && host.Driver == nil {
		return nil, errors.New("VDP driver bridge unavailable")
	}
	for _, d := range manifest.Drivers {
		if _, ok := m.drivers[d.Name]; ok || d.Name == "" {
			return nil, errors.New("invalid or duplicate driver")
		}
		m.drivers[d.Name] = nil
	}
	seen := make(map[string]bool)
	for _, rule := range manifest.Rules {
		if seen[rule.Name] || rule.Name == "" {
			return nil, errors.New("invalid or duplicate rule")
		}
		seen[rule.Name] = true
		r := reaction{Rule: rule}
		if err := r.compile(m, host); err != nil {
			return nil, fmt.Errorf("rule %s: %w", rule.Name, err)
		}
		m.rules = append(m.rules, r)
	}
	return m, nil
}

func (r *reaction) compile(m *installed, host *Host) error {
	var err error
	if len(r.Trigger) > 256 || len(r.Args) > 64<<10 || len(r.Predicate) > 1024 || len(r.Action) > 128 || len(r.Selector) > 2048 {
		return errors.New("rule exceeds limits")
	}
	if r.when, err = parseCondition(r.Predicate); err != nil {
		return err
	}
	if strings.HasPrefix(r.Trigger, "bus:") {
		r.Trigger = "bus." + r.Trigger[4:]
	}
	switch {
	case r.Trigger == "apply":
	case strings.HasPrefix(r.Trigger, "bus.") && validTopic(r.Trigger[4:]):
		err = m.gate.Require("bus")
	case r.Trigger == "graph.changed" || r.Trigger == "uia.changed":
		err = m.gate.Require("graph")
		if err == nil && host != nil && host.Graph == nil {
			err = errors.New("graph unavailable")
		}
	case strings.HasPrefix(r.Trigger, "cell:") && len(r.Trigger) > 5:
		if len(m.drivers) == 0 {
			err = m.gate.Require("graph")
			if err == nil && host != nil && host.Graph == nil {
				err = errors.New("state cell provider unavailable")
			}
		}
	case strings.HasPrefix(r.Trigger, "timer:"):
		r.every, err = time.ParseDuration(r.Trigger[6:])
		if err != nil || r.every < 10*time.Millisecond || r.every > 24*time.Hour {
			return errors.New("timer must be between 10ms and 24h")
		}
	default:
		return fmt.Errorf("unsupported trigger %q", r.Trigger)
	}
	if err != nil {
		return err
	}
	if r.Transform != "" {
		if r.Transform != "proto" && r.Transform != "wasm" {
			return errors.New("invalid binary transform")
		}
		if !strings.HasPrefix(r.Trigger, "cell:") && !strings.HasPrefix(r.Trigger, "bus.") {
			return errors.New("binary transforms require a bus or cell payload")
		}
	}
	if r.Selector != "" && !strings.HasPrefix(r.Action, "vdp.") {
		if err := m.gate.Require("graph"); err != nil {
			return err
		}
	}
	if r.Args != "" && !json.Valid([]byte(r.Args)) {
		return errors.New("invalid JSON args")
	}
	switch r.Action {
	case "bus.publish", "graph.invoke", "graph.write", "vdp.invoke", "vdp.write":
		decoder := json.NewDecoder(strings.NewReader(r.Args))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&r.args); err != nil {
			return fmt.Errorf("invalid action arguments: %w", err)
		}
		prefix, _, _ := strings.Cut(r.Action, ".")
		if err := m.gate.Require(prefix); err != nil {
			return err
		}
		switch prefix {
		case "bus":
			if !validTopic(r.args.Topic) || "bus."+r.args.Topic == r.Trigger {
				return errors.New("invalid or recursive bus topic")
			}
			if r.Selector != "" && r.Trigger != "graph.changed" && r.Trigger != "uia.changed" {
				return errors.New("bus.publish selector requires graph.changed")
			}
			if host != nil && host.Publish == nil {
				return errors.New("bus unavailable")
			}
			return nil
		case "vdp":
			if _, ok := m.drivers[r.args.Driver]; !ok {
				return fmt.Errorf("unknown driver %q", r.args.Driver)
			}
		case "graph":
			if host != nil && host.Graph == nil {
				return errors.New("graph unavailable")
			}
		}
		if r.args.Name == "" || r.args.Node != "" && r.Selector != "" {
			return errors.New("expected name and unambiguous node or selector")
		}
		if strings.HasSuffix(r.Action, ".write") && r.args.Value == nil {
			return errors.New("state write requires value")
		}
		if r.args.Node == "" && r.Selector == "" && (r.Trigger == "apply" || r.every != 0 || strings.HasPrefix(r.Trigger, "bus.")) {
			return errors.New("graph action requires node or selector")
		}
	default:
		if strings.TrimSpace(r.Action) == "" {
			return errors.New("empty action")
		}
		required := resourceCaps[r.Action]
		if len(required) > 0 && r.Trigger != "apply" {
			return errors.New("resource actions require the apply trigger")
		}
		if caps := reactiveCaps[r.Action]; caps != nil {
			required = caps
			if _, err := DecodeAction(r.Rule, m.meta.ID); err != nil {
				return err
			}
		}
		if host != nil {
			r.custom = host.Actions[r.Action]
			if r.custom.Run == nil && r.custom.Bind == nil {
				return fmt.Errorf("unsupported action %q", r.Action)
			}
			if len(required) == 0 {
				required = r.custom.Requires
			}
		}
		if len(required) == 0 {
			return fmt.Errorf("unsupported or unscoped action %q", r.Action)
		}
		for _, cap := range required {
			if err := m.gate.Require(cap); err != nil {
				return err
			}
		}
	}
	return nil
}

func validTopic(s string) bool {
	return len(s) > 0 && len(s) <= 128 && strings.TrimSpace(s) == s && !strings.ContainsAny(s, "\x00\r\n*")
}

func (s *Stack) execute(ctx context.Context, m *installed, r *reaction, e graph.Event) (Undo, error) {
	if r.custom.Run != nil {
		return r.custom.Run(ctx, m.meta.ID, r.Rule, e)
	}
	if r.Action == "bus.publish" {
		data := r.args.Data
		if data == nil {
			data = e.Data
		}
		if data == nil {
			data = json.RawMessage("null")
		}
		return nil, s.host.Publish(ctx, r.args.Topic, bytes.Clone(data))
	}
	provider := s.host.Graph
	if strings.HasPrefix(r.Action, "vdp.") {
		provider = m.drivers[r.args.Driver]
	}
	nodeID := r.args.Node
	nodes, err := provider.Query(ctx, graph.Selector{CSS: r.Selector})
	if err != nil {
		return nil, err
	}
	if r.Selector != "" {
		if len(nodes) != 1 {
			return nil, fmt.Errorf("selector resolved to %d nodes, expected one", len(nodes))
		}
		nodeID = nodes[0].ID
	} else if nodeID == "" {
		nodeID = e.Node
	}
	index := slices.IndexFunc(nodes, func(n graph.Node) bool { return n.ID == nodeID })
	if index < 0 || nodeID == "" {
		return nil, fmt.Errorf("unknown graph node %q", nodeID)
	}
	selected := &nodes[index]
	write := strings.HasSuffix(r.Action, ".write")
	if provider.Kind() == graph.VDP || selected.Kind == graph.VDP {
		ctx = graph.WithOwner(ctx, "mod "+m.meta.ID)
		if err := m.gate.Require("vdp"); err != nil {
			return nil, err
		}
	}
	key := fmt.Sprintf("%q/%q/%t/%q", provider.ID(), nodeID, write, r.args.Name)
	s.mu.Lock()
	owner := s.owners[key]
	if owner == "" {
		s.owners[key] = m.meta.ID
	}
	s.mu.Unlock()
	if owner != "" && owner != m.meta.ID {
		return nil, fmt.Errorf("resource already owned by %q", owner)
	}
	release := func() {
		if owner == "" {
			s.mu.Lock()
			delete(s.owners, key)
			s.mu.Unlock()
		}
	}
	var effect graph.Effect
	if write {
		ref := graph.CellRef{Node: nodeID, Name: r.args.Name}
		cell, readErr := provider.Read(ctx, ref)
		if readErr != nil {
			release()
			return nil, readErr
		}
		if !cell.Writable {
			release()
			return nil, errors.New("state cell is read-only")
		}
		if bytes.Equal(cell.Value, r.args.Value) {
			release()
			return nil, nil
		}
		effect, err = provider.Write(ctx, graph.Write{Cell: ref, Value: bytes.Clone(r.args.Value), Expected: &cell.Revision})
		if err == nil && effect.UndoID == "" {
			// A provider without undo tokens can still restore a cell using
			// compare-and-swap. Never overwrite an intervening external edit.
			before := bytes.Clone(cell.Value)
			return func(undoCtx context.Context) error {
				current, err := provider.Read(undoCtx, ref)
				if err != nil {
					return err
				}
				if !bytes.Equal(current.Value, before) {
					if !bytes.Equal(current.Value, r.args.Value) {
						return errors.New("cell changed since write")
					}
					if _, err := provider.Write(undoCtx, graph.Write{Cell: ref, Value: before, Expected: &current.Revision}); err != nil {
						return err
					}
				}
				release()
				return nil
			}, nil
		}
	} else {
		reversible := false
		for _, a := range selected.Actions {
			if a.Name == r.args.Name {
				reversible = a.Reversible
				break
			}
		}
		if !reversible {
			err = errors.New("action is missing or not reversible")
		} else {
			effect, err = provider.Invoke(ctx, graph.Action{Node: nodeID, Name: r.args.Name, Args: bytes.Clone(r.args.Args)})
		}
	}
	if effect.UndoID == "" {
		release()
		if err == nil {
			err = errors.New("provider did not supply rollback ID")
		}
		return nil, err
	}
	return func(undoCtx context.Context) error {
		if err := provider.Rollback(undoCtx, effect.UndoID); err != nil {
			return err
		}
		release()
		return nil
	}, err
}
