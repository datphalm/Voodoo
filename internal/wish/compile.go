package wish

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
)

type Spec struct {
	ID       string          `json:"id"`
	Target   string          `json:"target"`
	Priority int32           `json:"priority,omitempty"`
	Selector string          `json:"selector,omitempty"`
	Action   string          `json:"action"`
	Driver   string          `json:"driver,omitempty"`
	Backend  string          `json:"backend,omitempty"`
	Name     string          `json:"name,omitempty"`
	Value    json.RawMessage `json:"value,omitempty"`
	Args     json.RawMessage `json:"args,omitempty"`
	Topic    string          `json:"topic,omitempty"`
	Expect   json.RawMessage `json:"expect,omitempty"`
	// Offline inputs are the selected node set and an optional change to it.
	Snapshot []graph.Node     `json:"snapshot,omitempty"`
	Diff     *graph.GraphDiff `json:"diff,omitempty"`
}

type Bundle struct{ Manifest []byte }

// Applying a compiled package must check its lock even without --lock.
const lockRequirement = "\n[lock]\nrequired = true\n"

type arguments struct {
	Driver string          `json:"driver,omitempty"`
	Node   graph.NodeID    `json:"node,omitempty"`
	Name   string          `json:"name,omitempty"`
	Value  json.RawMessage `json:"value,omitempty"`
	Args   json.RawMessage `json:"args,omitempty"`
	Topic  string          `json:"topic,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

func (spec Spec) selectNode(ctx context.Context, p graph.GraphProvider) (graph.Node, error) {
	if p != nil {
		if spec.Snapshot != nil || spec.Diff != nil {
			return graph.Node{}, errors.New("choose either live or snapshot input")
		}
		if spec.Selector == "" {
			return graph.Node{}, errors.New("live graph action requires a selector")
		}
		nodes, err := p.Query(ctx, graph.Selector{CSS: spec.Selector})
		if err != nil {
			return graph.Node{}, err
		}
		if len(nodes) != 1 || nodes[0].ID == "" {
			return graph.Node{}, errors.New("selector must resolve to exactly one node")
		}
		return nodes[0], nil
	}
	nodes := make(map[graph.NodeID]graph.Node)
	for _, n := range spec.Snapshot {
		if _, duplicate := nodes[n.ID]; duplicate || n.ID == "" {
			return graph.Node{}, errors.New("invalid snapshot node ID")
		}
		nodes[n.ID] = n
	}
	if d := spec.Diff; d != nil {
		for _, n := range d.Added {
			nodes[n.ID] = n
		}
		for _, n := range d.Updated {
			nodes[n.ID] = n
		}
		for _, id := range d.Removed {
			delete(nodes, id)
		}
	}
	if spec.Selector != "" && len(nodes) > 1 {
		matches, err := graph.Filter(slices.Collect(maps.Values(nodes)), graph.Selector{CSS: spec.Selector})
		if err != nil {
			return graph.Node{}, err
		}
		if len(matches) == 1 {
			return matches[0], nil
		}
		return graph.Node{}, errors.New("snapshot selector must resolve to one node")
	}
	if len(nodes) == 1 {
		for _, n := range nodes {
			if n.ID != "" {
				return n, nil
			}
		}
	}
	return graph.Node{}, errors.New("provide a single selected graph node")
}

func Compile(ctx context.Context, spec Spec, p graph.GraphProvider) (*Bundle, error) {
	b, err := render(ctx, spec, p)
	if err != nil {
		return nil, err
	}
	m, err := modpkg.ParseManifest(b.Manifest)
	if err != nil {
		return nil, err
	}
	if spec.Action == "vdp.invoke" {
		if _, _, err := modpkg.LocalDriver(&modpkg.LoadedMod{Manifest: m}); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func render(ctx context.Context, spec Spec, p graph.GraphProvider) (*Bundle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := validate(&spec); err != nil {
		return nil, err
	}
	args := arguments{Name: spec.Name}
	capabilities := []string{"graph"}
	if spec.Action == "vdp.invoke" {
		// This is an offline recipe. Only Verify needs a connected provider.
		capabilities = []string{"vdp"}
		args.Driver, args.Node, args.Args = spec.Driver, graph.NodeID(modpkg.LocalDriverNode(spec.Driver)), spec.Args
	} else if spec.Action == "bus.publish" {
		capabilities = []string{"bus"}
		args.Topic, args.Data = spec.Topic, spec.Value
	} else {
		node, err := spec.selectNode(ctx, p)
		if err != nil {
			return nil, err
		}
		if node.Kind == graph.VDP {
			capabilities = append(capabilities, "vdp")
		}
		if spec.Selector == "" {
			args.Node = node.ID
			if !safeString(string(node.ID)) {
				return nil, errors.New("invalid node ID")
			}
		}
		if spec.Action == "graph.write" {
			cell, err := writable(node, spec.Name)
			if err != nil {
				return nil, err
			}
			if spec.Expect != nil && !sameJSON(cell.Value, spec.Expect) {
				return nil, errors.New("state precondition failed")
			}
			args.Value = spec.Value
		} else {
			if !reversible(node, spec.Name) {
				return nil, errors.New("action is missing or irreversible")
			}
			args.Args = spec.Args
		}
	}
	data, err := json.Marshal(args)
	if err != nil {
		return nil, err
	}
	quote := func(s string) string { b, _ := json.Marshal(s); return string(b) }
	var out strings.Builder
	caps, _ := json.Marshal(capabilities)
	fmt.Fprintf(&out, `[mod]
id = %s
version = "0.3.0"
schema = 3
priority = %d
targets = [%s]
capabilities = %s
`, quote(spec.ID), spec.Priority, quote(spec.Target), caps)
	if spec.Driver != "" {
		fmt.Fprintf(&out, "\n[drivers.%s]\ntransport = \"stdio\"\ncommand = \"voodoo-driver-%s.exe\"\n", spec.Driver, spec.Driver)
		if spec.Backend != "" {
			fmt.Fprintf(&out, "args = [\"-backend\",%s]\n", quote(spec.Backend))
		}
	}
	fmt.Fprintf(&out, `
[rules.apply]
trigger = "apply"
action = %s
`, quote(spec.Action))
	if spec.Selector != "" {
		fmt.Fprintf(&out, "selector = %s\n", quote(spec.Selector))
	}
	fmt.Fprintf(&out, "args = %s\n", quote(string(data)))
	out.WriteString(lockRequirement)
	return &Bundle{Manifest: []byte(out.String())}, nil
}

func validate(s *Spec) error {
	for _, field := range []string{s.ID, s.Target, s.Selector, s.Topic, s.Name, s.Driver, s.Backend} {
		if !safeString(field) || strings.TrimSpace(field) != field {
			return errors.New("invalid wish field")
		}
	}
	if s.ID == "" || s.Target == "" {
		return errors.New("wish requires id and target")
	}
	if s.Action != "vdp.invoke" && (s.Driver != "" || s.Backend != "") {
		return errors.New("driver and backend require vdp.invoke")
	}
	switch s.Action {
	case "vdp.invoke":
		if s.Target != "local" || modpkg.LocalDriverNode(s.Driver) == "" || s.Name != "recipe.apply" ||
			s.Args == nil || s.Topic != "" || s.Value != nil || s.Expect != nil || s.Selector != "" || s.Snapshot != nil || s.Diff != nil {
			return errors.New("vdp.invoke requires only a local driver recipe and its arguments")
		}
	case "bus.publish":
		if s.Topic == "" || len(s.Topic) > 128 || strings.ContainsAny(s.Topic, "*\r\n") || s.Name != "" || s.Selector != "" || s.Value == nil || s.Expect != nil || s.Args != nil {
			return errors.New("publish requires topic and value")
		}
	case "graph.invoke":
		if s.Name == "" || s.Topic != "" || s.Value != nil || s.Expect != nil {
			return errors.New("invoke requires an action name and optional args")
		}
	case "graph.write":
		if s.Name == "" || s.Topic != "" || s.Value == nil || s.Args != nil {
			return errors.New("write requires a cell name and value")
		}
	default:
		return errors.New("unsupported wish action")
	}
	if s.Selector != "" {
		// A preselected snapshot can contain only the leaf of a selector.
		// Check syntax even when Compile doesn't need to query a provider.
		if _, err := graph.Filter(nil, graph.Selector{CSS: s.Selector}); err != nil {
			return err
		}
	}
	for _, field := range []*json.RawMessage{&s.Value, &s.Args, &s.Expect} {
		if *field == nil {
			continue
		}
		canonical, err := canonicalJSON(*field)
		if err != nil {
			return err
		}
		*field = canonical
	}
	return nil
}

func safeString(s string) bool {
	if len(s) > 64<<10 || !utf8.ValidString(s) || strings.ContainsRune(s, '\x00') {
		return false
	}
	v := strings.ToLower(s)
	for _, word := range []string{"bearer ", "authorization:", "token=", "password=", "cookie:", "-----begin private key"} {
		if strings.Contains(v, word) {
			return false
		}
	}
	return true
}

func safePayload(v any, depth int) bool {
	if depth > 64 {
		return false
	}
	switch v := v.(type) {
	case map[string]any:
		for k, x := range v {
			key := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(k, "-", ""), "_", ""))
			for _, reserved := range []string{"token", "cookie", "password", "secret", "authorization", "apikey", "privatekey"} {
				if strings.Contains(key, reserved) {
					return false
				}
			}
			if !safeString(k) || !safePayload(x, depth+1) {
				return false
			}
		}
	case []any:
		for _, x := range v {
			if !safePayload(x, depth+1) {
				return false
			}
		}
	case string:
		return safeString(v)
	}
	return true
}

func canonicalJSON(raw []byte) ([]byte, error) {
	if len(raw) > 64<<10 || !jsontext.Value(raw).IsValid() {
		return nil, errors.New("invalid JSON payload size, encoding or duplicate key")
	}
	var value any
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if d.Decode(&value) != nil || !safePayload(value, 0) {
		return nil, errors.New("invalid or confidential JSON payload")
	}
	return json.Marshal(value)
}

func sameJSON(a, b []byte) bool {
	if bytes.Equal(a, b) {
		return json.Valid(a)
	}
	x, err := canonicalJSON(a)
	if err != nil {
		return false
	}
	y, err := canonicalJSON(b)
	return err == nil && bytes.Equal(x, y)
}

func writable(n graph.Node, name string) (graph.StateCell, error) {
	for _, c := range n.Cells {
		if c.Name == name && c.Writable {
			return c, nil
		}
	}
	return graph.StateCell{}, errors.New("cell is missing or read-only")
}

func reversible(n graph.Node, name string) bool {
	return slices.ContainsFunc(n.Actions, func(a graph.ActionSpec) bool { return a.Name == name && a.Reversible })
}

func (b *Bundle) Write(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return errors.New("wish output directory required")
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	// The CLI hashes everything in this directory. Never bless an unrelated
	// file, follow a destination link, or replace an existing lock.
	st, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return errors.New("wish output must be a directory, not a link")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	d, err := root.Open(".")
	if err != nil {
		return err
	}
	_, err = d.ReadDir(1)
	d.Close()
	if err == nil {
		// Preserve the exclusive create error for callers using os.IsExist.
		return &os.PathError{Op: "write wish (output directory must be empty)", Path: dir, Err: os.ErrExist}
	}
	if !errors.Is(err, io.EOF) {
		return err
	}
	f, err := root.OpenFile("mod.toml", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b.Manifest)
	if err = errors.Join(err, f.Close()); err != nil {
		_ = root.Remove("mod.toml")
	}
	return err
}
