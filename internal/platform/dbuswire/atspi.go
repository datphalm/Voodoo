package dbuswire

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"voodoo/internal/graph"
)

const (
	accessible = "org.a11y.atspi.Accessible"
	registry   = "org.a11y.atspi.Registry"
	rootPath   = "/org/a11y/atspi/accessible/root"
)

type object struct{ bus, path string }

func (m Message) children(parent string, limit int) ([]object, error) {
	if m.header(8).text != "a(so)" {
		return nil, errWire
	}
	r := reader{data: m.Body, order: m.order()}
	size, ok := r.uint32()
	// The array size excludes padding before the first 8-byte struct.
	if !ok || !r.skip(8) || size != uint32(len(r.data)-r.pos) {
		return nil, errWire
	}
	var out []object
	for r.pos < len(r.data) && len(out) < limit {
		if !r.skip(8) {
			return nil, errWire
		}
		bus, ok := r.text('s')
		if !ok || len(bus) > 255 {
			return nil, errWire
		}
		path, ok := r.text('o')
		if !ok || len(path) > 2048 {
			return nil, errWire
		}
		if path == "/org/a11y/atspi/null" {
			continue
		}
		if bus == "" {
			bus = parent
		}
		if !strings.HasPrefix(bus, ":") {
			return nil, errWire
		}
		out = append(out, object{bus, path})
	}
	return out, nil
}

func (b *Bus) processID(ctx context.Context, name string) (uint32, error) {
	m, err := b.call(ctx, busName, busPath, busName, "GetConnectionUnixProcessID", name)
	if err != nil {
		return 0, err
	}
	if m.header(8).text != "u" || len(m.Body) != 4 {
		return 0, errWire
	}
	return m.order().Uint32(m.Body), nil
}

func (b *Bus) describe(ctx context.Context, obj object, provider string, parent graph.NodeID, pid uint32) (graph.Node, error) {
	role, err := b.call(ctx, obj.bus, obj.path, accessible, "GetRoleName")
	if err != nil {
		return graph.Node{}, err
	}
	name, err := role.stringValue("s")
	if err != nil || len(name) > 256 {
		return graph.Node{}, errWire
	}
	n := graph.Node{
		ID: graph.NodeID(obj.bus + obj.path), Parent: parent, Kind: graph.UIA, Provider: provider,
		Role:       strings.ReplaceAll(strings.ToLower(name), " ", ""),
		Actions:    []graph.ActionSpec{{Name: "inspect"}},
		Attributes: graph.AttributeMap{"framework": json.RawMessage("\"AT-SPI\"")},
	}
	n.Attributes["pid"], _ = json.Marshal(pid)
	switch n.Role {
	case "passwordtext", "password", "protected":
		n.Attributes["protected"] = json.RawMessage("true")
	case "entry":
		n.Role = "edit"
	case "pushbutton":
		n.Role = "button"
	case "frame":
		n.Role = "window"
	}
	if n.Attributes["protected"] == nil {
		prop, err := b.call(ctx, obj.bus, obj.path, "org.freedesktop.DBus.Properties", "Get", accessible, "Name")
		if err != nil {
			return graph.Node{}, err
		}
		n.Name, err = prop.stringValue("v")
		if err != nil {
			return graph.Node{}, err
		}
		if len(n.Name) > 2048 {
			n.Name = n.Name[:2048]
			for !utf8.ValidString(n.Name) {
				n.Name = n.Name[:len(n.Name)-1]
			}
		}
	}
	value, _ := json.Marshal(n.Name)
	n.Cells = []graph.StateCell{{Name: "name", Value: value}}
	return n, nil
}

func (b *Bus) Tree(ctx context.Context, provider string, pid uint32, depth, limit int) ([]graph.Node, error) {
	if limit < 1 || limit > 4096 || depth < 0 || depth > 32 {
		return nil, errWire
	}
	m, err := b.call(ctx, registry, rootPath, accessible, "GetChildren")
	if err != nil {
		return nil, err
	}
	roots, err := m.children(registry, 4096)
	if err != nil {
		return nil, err
	}
	pids := map[string]uint32{}
	seen := map[object]bool{}
	nodes := make([]graph.Node, 0, min(limit, 64))
	var walk func([]object, graph.NodeID, int) error
	walk = func(objects []object, parent graph.NodeID, level int) error {
		for _, obj := range objects {
			if len(nodes) >= limit {
				break
			}
			if seen[obj] {
				continue
			}
			if len(seen) >= 8192 {
				return errors.New("AT-SPI traversal limit exceeded")
			}
			seen[obj] = true
			owner, ok := pids[obj.bus]
			var remote remoteError
			if !ok {
				var err error
				owner, err = b.processID(ctx, obj.bus)
				if err != nil && !errors.As(err, &remote) {
					return err
				}
				pids[obj.bus] = owner
			}
			// A reference may cross application boundaries. Authorize the
			// owning bus name before asking for any accessible attributes.
			if owner == 0 || pid != 0 && owner != pid {
				continue
			}
			n, err := b.describe(ctx, obj, provider, parent, owner)
			if errors.As(err, &remote) {
				continue
			}
			if err != nil {
				return err
			}
			nodes = append(nodes, n)
			if level >= depth || len(nodes) >= limit || n.Attributes["protected"] != nil {
				continue
			}
			reply, err := b.call(ctx, obj.bus, obj.path, accessible, "GetChildren")
			if errors.As(err, &remote) {
				continue
			}
			if err != nil {
				return err
			}
			children, err := reply.children(obj.bus, limit)
			if err != nil {
				return err
			}
			if err := walk(children, n.ID, level+1); err != nil {
				return err
			}
		}
		return nil
	}
	if err := walk(roots, "", 0); err != nil {
		return nil, err
	}
	if len(nodes) == 0 && pid != 0 {
		return nil, fmt.Errorf("no AT-SPI application for PID %d", pid)
	}
	return nodes, nil
}
