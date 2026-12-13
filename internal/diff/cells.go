package diff

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"voodoo/internal/graph"
)

// Revisions belong to a write attempt, not the saved value: rewinding a cell
// normally increments its revision. Tuple keys avoid delimiter collisions.
func CaptureCells(ctx context.Context, p graph.GraphProvider, refs []graph.CellRef) (map[string]json.RawMessage, error) {
	if p == nil || len(refs) > 4096 {
		return nil, errors.New("invalid VDP cell scope")
	}
	out := make(map[string]json.RawMessage, len(refs))
	size := 0
	for _, ref := range refs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		key, _ := json.Marshal(ref)
		if ref.Node == "" || ref.Name == "" || out[string(key)] != nil {
			return nil, errors.New("invalid or duplicate cell reference")
		}
		c, err := p.Read(ctx, ref)
		if err != nil {
			return nil, err
		}
		size += len(key) + len(c.Value)
		if c.Name != ref.Name || !json.Valid(c.Value) || size > 8<<20 {
			return nil, errors.New("invalid or oversized VDP cell snapshot")
		}
		out[string(key)] = bytes.Clone(c.Value)
	}
	return out, nil
}

func RestoreCells(ctx context.Context, p graph.GraphProvider, values map[string]json.RawMessage) (err error) {
	if p == nil || len(values) > 4096 {
		return errors.New("invalid VDP cell scope")
	}
	if err := (Snapshot{VDP: values}).Validate(); err != nil {
		return err
	}
	type edit struct {
		graph.Write
		before json.RawMessage
		undo   string
	}
	var writes []edit
	for _, k := range slices.Sorted(maps.Keys(values)) {
		var ref graph.CellRef
		if json.Unmarshal([]byte(k), &ref) != nil || ref.Name == "" || ref.Node == "" {
			return errors.New("invalid VDP cell reference")
		}
		key, _ := json.Marshal(ref)
		if string(key) != k {
			return errors.New("noncanonical VDP cell reference")
		}
		c, e := p.Read(ctx, ref)
		if e != nil {
			return e
		}
		if c.Name != ref.Name || !json.Valid(c.Value) {
			return errors.New("invalid VDP cell")
		}
		if bytes.Equal(c.Value, values[k]) {
			continue
		}
		if !c.Writable {
			return fmt.Errorf("VDP cell %q is read-only", c.Name)
		}
		writes = append(writes, edit{Write: graph.Write{Cell: ref, Value: values[k], Expected: &c.Revision}, before: bytes.Clone(c.Value)})
	}
	done := 0
	defer func() {
		if err == nil || done == 0 {
			return
		}
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		for i := done - 1; i >= 0; i-- {
			w := writes[i]
			var e error
			if w.undo != "" {
				e = p.Rollback(cleanup, w.undo)
			} else {
				// A driver that omitted the promised token may have applied
				// the write. Never overwrite a later revision to compensate.
				var current graph.StateCell
				current, e = p.Read(cleanup, w.Cell)
				if e == nil && current.Revision == *w.Expected+1 && bytes.Equal(current.Value, w.Value) {
					_, e = p.Write(cleanup, graph.Write{Cell: w.Cell, Value: w.before, Expected: &current.Revision})
				}
			}
			if e == nil {
				var got graph.StateCell
				got, e = p.Read(cleanup, w.Cell)
				if e == nil && !bytes.Equal(got.Value, w.before) {
					e = errors.New("VDP rollback did not verify")
				}
			}
			if e != nil {
				err = errors.Join(err, fmt.Errorf("VDP rollback %q: %w", w.Cell.Name, e))
			}
		}
	}()
	for i, w := range writes {
		if err := ctx.Err(); err != nil {
			return err
		}
		effect, e := p.Write(ctx, w.Write)
		if e != nil {
			return e
		}
		writes[i].undo = effect.UndoID
		done++
		if effect.UndoID == "" {
			return errors.New("VDP write produced no rollback token")
		}
		got, e := p.Read(ctx, w.Cell)
		if e != nil {
			return e
		}
		if !bytes.Equal(got.Value, w.Value) {
			return fmt.Errorf("VDP cell %q did not restore", w.Cell.Name)
		}
	}
	return ctx.Err()
}
