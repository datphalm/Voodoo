package driverkit

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/signal"
	"reflect"
	"slices"
	"strings"
	"syscall"

	"voodoo/internal/graph"
	sdk "voodoo/sdk/vdp/go"
)

type Object = sdk.Object

type Node struct {
	ID, Parent, Role, Name        string
	Cells                         Object
	Writable, Actions, Reversible []string
}

// Implementations open their fixtures lazily, only after authentication.
// Write and Invoke must reserve an inverse through Change before mutation.
type Adapter interface {
	Snapshot() ([]Node, error)
	Write(*Session, string, string, any) (Object, error)
	Invoke(*Session, string, string, Object) (Object, error)
	Close() error
}

type Session struct {
	id            string
	driver        Adapter
	journal       sdk.Journal
	afterUndo     func() error
	revisions     map[graph.CellRef]uint64
	sequence      uint64
	subscriptions map[string]graph.Subscription
}

func Serve(id string, driver Adapter, events bool) error {
	s := Session{id: id, driver: driver, revisions: make(map[graph.CellRef]uint64)}
	methods := []string{"graph.query", "state.read", "state.write", "action.invoke", "rollback"}
	if events {
		methods = append(methods, "state.subscribe", "state.unsubscribe")
		s.subscriptions = make(map[string]graph.Subscription)
	}
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stop)
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-stop:
			_ = os.Stdin.Close()
		case <-done:
		}
	}()
	return sdk.Serve(os.Stdin, os.Stdout, id, methods, s.handle, func() (err error) {
		clear(s.subscriptions)
		defer func() { err = errors.Join(err, driver.Close()) }()
		return s.journal.Restore()
	})
}

func Main(id string, driver Adapter, events bool) {
	if err := Serve(id, driver, events); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func Value(v any) Object { return Object{"value": v} }

func (s *Session) bump(node, name string) {
	s.revisions[graph.CellRef{Node: graph.NodeID(node), Name: name}]++
	if name != "" {
		s.revisions[graph.CellRef{Node: graph.NodeID(node)}]++
	}
}

// Touch marks dependent observations changed by an action or property write.
func (s *Session) Touch(node string, names ...string) {
	for _, name := range names {
		s.bump(node, name)
	}
}

// Change reserves capacity and the inverse before apply. A rejected
// operation must leave the adapter unchanged. Successful inverses are
// consumed by the SDK only after they report success.
func (s *Session) Change(node, name string, apply func() (any, error), undo func() error) (Object, error) {
	return s.ChangeEvent(node, name, "", apply, undo)
}

// ChangeEvent publishes only a committed mutation. If publishing fails, a
// caller without a receipt must not be left with an unowned pending change.
func (s *Session) ChangeEvent(node, name, topic string, apply func() (any, error), undo func() error) (Object, error) {
	var publish func(bool) error
	if topic != "" {
		publish = func(restoring bool) error {
			if restoring {
				return nil
			}
			return s.Emit(node, name, topic, Object{"changed": true})
		}
	}
	return s.ChangeSet([]graph.CellRef{{Node: graph.NodeID(node), Name: name}}, apply, undo, publish)
}

// ChangeSet reserves one inverse for an atomic fixture command. All affected
// revisions advance before an observer can receive any of its notifications.
// The dispatcher serializes calls, including explicit rollbacks.
func (s *Session) ChangeSet(cells []graph.CellRef, apply func() (any, error), undo func() error, publish func(restoring bool) error) (Object, error) {
	bump := func() {
		for _, c := range cells {
			s.bump(string(c.Node), c.Name)
		}
	}
	armed := false
	committed := false
	id, err := s.journal.Save(func() error {
		if !armed {
			return nil
		}
		if err := undo(); err != nil {
			return err
		}
		bump()
		if committed && publish != nil && len(s.subscriptions) != 0 {
			s.afterUndo = func() error { return publish(true) }
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	armed = true
	result, err := apply()
	if err != nil {
		armed = false
		_, dropErr := s.journal.Rollback(id)
		return nil, errors.Join(err, dropErr)
	}
	bump()
	if publish != nil && len(s.subscriptions) != 0 {
		if err := publish(false); err != nil {
			_, restoreErr := s.journal.Rollback(id)
			return nil, errors.Join(err, restoreErr)
		}
	}
	committed = true
	return Object{"value": result, "undoId": id}, nil
}

// Revision returns the current committed revision for event metadata.
func (s *Session) Revision(cell graph.CellRef) uint64 { return s.revisions[cell] }

// Assign is for typed fixture properties with atomic, validated setters.
func (s *Session) Assign(node, name string, value any, get func() (any, error), set func(any) error) (Object, error) {
	before, err := get()
	if err != nil {
		return nil, err
	}
	return s.Change(node, name, func() (any, error) { return value, set(value) }, func() error {
		current, err := get()
		if err != nil {
			return err
		}
		if !reflect.DeepEqual(current, value) {
			return errors.New("fixture changed since write")
		}
		return set(before)
	})
}

func (s *Session) nodes() ([]graph.Node, error) {
	snap, err := s.driver.Snapshot()
	if err != nil {
		return nil, err
	}
	nodes := make([]graph.Node, 0, len(snap))
	for _, n := range snap {
		id := graph.NodeID(n.ID)
		item := graph.Node{ID: id, Parent: graph.NodeID(n.Parent), Role: n.Role, Name: n.Name, Provider: s.id, Kind: graph.VDP, Revision: s.revisions[graph.CellRef{Node: id}]}
		for _, key := range slices.Sorted(maps.Keys(n.Cells)) {
			data, err := json.Marshal(n.Cells[key])
			if err != nil {
				return nil, err
			}
			item.Cells = append(item.Cells, graph.StateCell{Name: key, Value: data, Writable: slices.Contains(n.Writable, key), Revision: s.revisions[graph.CellRef{Node: id, Name: key}]})
		}
		for _, key := range n.Actions {
			item.Actions = append(item.Actions, graph.ActionSpec{Name: key, Reversible: slices.Contains(n.Reversible, key)})
		}
		nodes = append(nodes, item)
	}
	return nodes, nil
}

func decode(p Object, dst any) error {
	// json/v2 decodes null into a zero value even for non-nullable strings.
	// A null filter must not broaden an event subscription to all topics.
	for _, v := range p {
		if v == nil {
			return sdk.Invalid
		}
	}
	data, err := json.Marshal(p)
	if err != nil || jsonv2.Unmarshal(data, dst, jsonv2.RejectUnknownMembers(true)) != nil {
		return sdk.Invalid
	}
	return nil
}

func ref(p Object) (graph.CellRef, bool) {
	node, _ := p["node"].(string)
	name, _ := p["name"].(string)
	return graph.CellRef{Node: graph.NodeID(node), Name: name}, len(p) == 2 && node != "" && name != ""
}

func (s *Session) handle(method string, p Object) (any, error) {
	switch method {
	case "graph.query":
		var selector graph.Selector
		if decode(p, &selector) != nil {
			return nil, sdk.Invalid
		}
		if _, err := graph.Filter(nil, selector); err != nil {
			return nil, sdk.Invalid
		}
		nodes, err := s.nodes()
		if err != nil {
			return nil, err
		}
		filtered, err := graph.Filter(nodes, selector)
		if err != nil {
			return nil, sdk.Invalid
		}
		return filtered, nil
	case "state.read":
		key, ok := ref(p)
		if !ok {
			break
		}
		nodes, err := s.nodes()
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			if n.ID == key.Node {
				for _, cell := range n.Cells {
					if cell.Name == key.Name {
						return cell, nil
					}
				}
			}
		}
	case "state.write":
		cell, _ := p["cell"].(Object)
		key, ok := ref(cell)
		value, present := p["value"]
		expected, cas := p["expected"]
		if !ok || !present || cas && (len(p) != 3 || expected != float64(s.revisions[key])) || !cas && len(p) != 2 {
			break
		}
		return s.driver.Write(s, string(key.Node), key.Name, value)
	case "action.invoke":
		node, _ := p["node"].(string)
		name, _ := p["name"].(string)
		raw, has := p["args"]
		args, ok := raw.(Object)
		if node == "" || name == "" || has && (!ok || len(p) != 3) || !has && len(p) != 2 {
			break
		}
		return s.driver.Invoke(s, node, name, args)
	case "rollback":
		id, ok := p["undoId"].(string)
		if ok && len(p) == 1 {
			result, err := s.journal.Rollback(id)
			// A broken event pipe cannot make an already restored inverse
			// replayable. Consume the receipt before publishing the change.
			if publish := s.afterUndo; publish != nil {
				s.afterUndo = nil
				err = errors.Join(err, publish())
			}
			return result, err
		}
	case "state.subscribe", "state.unsubscribe":
		if s.subscriptions == nil {
			return nil, sdk.Unsupported
		}
		id, _ := p["id"].(string)
		_, exists := s.subscriptions[id]
		if id == "" || len(id) > 128 {
			break
		}
		if method == "state.unsubscribe" {
			if len(p) != 1 || !exists {
				break
			}
			delete(s.subscriptions, id)
			return Object{}, nil
		}
		filter, _ := p["filter"].(Object)
		var sub graph.Subscription
		selector, ok := filter["selector"].(Object)
		if !ok || len(p) != 2 || exists || len(s.subscriptions) >= 64 || decode(filter, &sub) != nil ||
			decode(selector, &sub.Selector) != nil || slices.Contains(sub.Topics, "") ||
			slices.ContainsFunc(sub.Cells, func(ref graph.CellRef) bool { return ref.Node == "" || ref.Name == "" }) {
			break
		}
		if _, err := graph.Filter(nil, sub.Selector); err != nil {
			break
		}
		s.subscriptions[id] = sub
		return Object{}, nil
	default:
		return nil, sdk.Unsupported
	}
	return nil, sdk.Invalid
}

// Match the registry's exact and trailing-star topic filters.
func acceptsTopic(topics []string, topic string) bool {
	return len(topics) == 0 || slices.ContainsFunc(topics, func(pattern string) bool {
		prefix, wildcard := strings.CutSuffix(pattern, "*")
		return pattern == topic || wildcard && strings.HasPrefix(topic, prefix)
	})
}

// Emit runs synchronously with dispatch. Only matching subscriptions receive it.
func (s *Session) Emit(node, cell, topic string, data any) error {
	if len(s.subscriptions) == 0 {
		return nil
	}
	var nodes []graph.Node
	key := graph.CellRef{Node: graph.NodeID(node), Name: cell}
	s.sequence++
	for id, sub := range s.subscriptions {
		if !acceptsTopic(sub.Topics, topic) || len(sub.Cells) > 0 && !slices.Contains(sub.Cells, key) {
			continue
		}
		q := sub.Selector
		if q.Provider != "" && q.Provider != s.id || q.Kind != "" && q.Kind != graph.VDP {
			continue
		}
		// Unfiltered subscribers (including the graph registry) need no
		// extra fixture round trip per event. Share a single snapshot if
		// one or more subscriptions require inspecting node metadata.
		if q.CSS != "" || len(q.Attributes) != 0 {
			if nodes == nil {
				var err error
				nodes, err = s.nodes()
				if err != nil {
					return err
				}
			}
			selected, err := graph.Filter(nodes, q)
			if err != nil {
				return err
			}
			if !slices.ContainsFunc(selected, func(n graph.Node) bool { return n.ID == key.Node }) {
				continue
			}
		}
		if err := sdk.Emit(os.Stdout, id, Object{"sequence": s.sequence, "node": node, "cell": cell, "topic": topic, "data": data}); err != nil {
			return err
		}
	}
	return nil
}
