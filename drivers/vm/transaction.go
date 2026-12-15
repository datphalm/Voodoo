package main

import (
	"errors"
	"strings"

	kit "voodoo/drivers/internal/driverkit"
	"voodoo/internal/graph"
	sdk "voodoo/sdk/vdp/go"
)

// Retain only the path, declared type and canonical values. Resolve the live
// storage again on every command, even after a managed collection.
type edit struct {
	key
	path, kind, before, after string
}

func plan(f field, value any) (edit, error) {
	after, ok := f.literal(value)
	if !ok {
		return edit{}, sdk.Invalid
	}
	before, ok := f.literal(f.value)
	if !ok {
		return edit{}, errors.New("invalid VM preimage")
	}
	return edit{f.key, f.path, f.kind, before, after}, nil
}

func (d *vmDriver) change(s *kit.Session, f field, v any) (object, error) {
	item, err := plan(f, v)
	if err != nil {
		return nil, err
	}
	return d.commit(s, []edit{item}, false)
}

// A single snapshot supplies all preimages. No setters run until the whole
// request is well typed, unambiguous and invertible.
func (d *vmDriver) batch(s *kit.Session, args object) (object, error) {
	writes, ok := args["writes"].([]any)
	if !ok || len(args) != 1 || len(writes) == 0 || len(writes) > 32 {
		return nil, sdk.Invalid
	}
	t, err := d.inspect("status")
	if err != nil {
		return nil, err
	}
	seen := make(map[key]bool, len(writes))
	changes := make([]edit, 0, len(writes))
	for _, raw := range writes {
		w, _ := raw.(object)
		path, _ := w["path"].(string)
		v, present := w["value"]
		f, found := t.paths[path]
		if len(w) != 2 || !present || !found || seen[f.key] {
			return nil, sdk.Invalid
		}
		next, err := plan(f, v)
		if err != nil {
			return nil, err
		}
		seen[f.key] = true
		changes = append(changes, next)
	}
	return d.commit(s, changes, true)
}

func (e edit) literal(undo bool) string {
	if undo {
		return e.before
	}
	return e.after
}

func matches(t *tree, changes []edit, undo bool) bool {
	for _, e := range changes {
		f := t.fields[e.key]
		actual, ok := f.literal(f.value)
		if !ok || f.kind != e.kind || f.path != e.path || actual != e.literal(undo) {
			return false
		}
	}
	return true
}

func command(changes []edit, batch, undo bool) string {
	var line strings.Builder
	if batch {
		line.WriteString("batch")
	} else {
		line.WriteString("set")
	}
	for _, e := range changes {
		line.WriteString(" " + e.node + " " + e.name + " " + e.literal(undo))
	}
	return line.String()
}

func (d *vmDriver) commit(s *kit.Session, changes []edit, batch bool) (object, error) {
	cells := make([]graph.CellRef, len(changes))
	for i, e := range changes {
		cells[i] = graph.CellRef{Node: graph.NodeID(e.node), Name: e.name}
	}

	// Both directions are one target-side operation. Never write a prefix
	// if any field has drifted since the original receipt was issued.
	apply := func() (any, error) {
		t, err := d.inspect(command(changes, batch, false))
		if err != nil {
			return nil, err
		}
		if !matches(t, changes, false) {
			// A successful fixture reply with inconsistent data cannot be
			// trusted for further writes. EOF restores the process baseline.
			return nil, errors.Join(errors.New("VM write readback mismatch"), d.child.Close())
		}
		if !batch {
			return t.fields[changes[0].key].value, nil
		}
		values := make([]object, len(changes))
		for i, e := range changes {
			values[i] = object{"path": e.path, "value": t.fields[e.key].value}
		}
		return values, nil
	}
	restore := func() error {
		t, err := d.inspect("status")
		if err != nil {
			return err
		}
		if !matches(t, changes, false) {
			return errors.New("VM field changed outside receipt")
		}
		t, err = d.inspect(command(changes, batch, true))
		if err != nil {
			return err
		}
		if !matches(t, changes, true) {
			return errors.Join(errors.New("VM restore readback mismatch"), d.child.Close())
		}
		return nil
	}
	publish := func(undo bool) error {
		for i, e := range changes {
			if !undo {
				if err := s.Emit(e.node, e.name, "vm.mutate", object{"changed": true}); err != nil {
					return err
				}
			}
			if e.before != e.after {
				data := object{"changed": true, "undo": undo, "revision": s.Revision(cells[i])}
				if err := s.Emit(e.node, e.name, "vm.watch", data); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return s.ChangeSet(cells, apply, restore, publish)
}
