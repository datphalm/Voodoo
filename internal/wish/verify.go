package wish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
)

// Verify revalidates the artifact against the current node. Only the generated
// declarative rule can run here. Bus delivery is explicit and cannot be recalled.
func Verify(ctx context.Context, manifest []byte, p graph.GraphProvider, publish func(context.Context, string, json.RawMessage) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	m, err := modpkg.ParseManifest(manifest)
	if err != nil {
		return err
	}
	if len(m.Mod.Targets) != 1 || len(m.Rules) != 1 {
		return errors.New("expected a single compiled wish rule")
	}
	r := m.Rules[0]
	var args arguments
	if err := json.Unmarshal([]byte(r.Args), &args); err != nil {
		return err
	}
	spec := Spec{ID: m.Mod.ID, Target: m.Mod.Targets[0], Priority: m.Mod.Priority, Selector: r.Selector, Action: r.Action, Name: args.Name, Topic: args.Topic, Value: args.Value, Args: args.Args}
	var n graph.Node
	if r.Action == "bus.publish" {
		if publish == nil {
			return errors.New("wish verification needs a bus publisher")
		}
		spec.Value = args.Data
	} else {
		if p == nil {
			return errors.New("wish verification needs a live graph")
		}
		filter := graph.Selector{CSS: r.Selector}
		if r.Action == "vdp.invoke" {
			d, action, err := modpkg.LocalDriver(&modpkg.LoadedMod{Manifest: m})
			if err != nil {
				return err
			}
			if m.Lock == nil || !m.Lock.Required {
				return errors.New("driver wishes require a lock")
			}
			spec.Driver, args.Node = d.Name, action.Node
			if len(d.Args) >= 2 {
				spec.Backend = d.Args[1]
			}
			filter.Provider, filter.Kind = d.Name, graph.VDP
		}
		nodes, err := p.Query(ctx, filter)
		if err != nil {
			return err
		}
		for _, candidate := range nodes {
			if args.Node != "" && args.Node != candidate.ID {
				continue
			}
			if n.ID != "" {
				return errors.New("ambiguous wish selector")
			}
			n = candidate
		}
		if spec.Driver != "" {
			if n.Kind != graph.VDP || n.Provider != spec.Driver || !reversible(n, spec.Name) {
				return errors.New("wish requires the connected reversible recipe provider")
			}
			if spec.Backend != "" {
				cell, err := p.Read(ctx, graph.CellRef{Node: n.ID, Name: "backend"})
				var backend string
				if err != nil || json.Unmarshal(cell.Value, &backend) != nil || backend != spec.Backend {
					return errors.New("connected driver backend differs from wish")
				}
			}
		} else {
			spec.Snapshot = []graph.Node{n}
		}
	}
	// A successful byte comparison below means we already parsed this
	// exact manifest above. Only reconstruct its canonical encoding here.
	compiled, err := render(ctx, spec, nil)
	if err != nil {
		return err
	}
	// Older compiler versions wrote a separate lock without declaring it in
	// mod.toml. The caller verifies the on-disk lock for both forms.
	want := compiled.Manifest
	if m.Lock == nil {
		want = bytes.TrimSuffix(want, []byte(lockRequirement))
	}
	if bytes.Contains(manifest, []byte("\r\n")) {
		manifest = bytes.ReplaceAll(manifest, []byte("\r\n"), []byte("\n"))
	}
	if !bytes.Equal(manifest, want) {
		return errors.New("manifest differs from generated wish artifact")
	}
	if r.Action == "bus.publish" {
		return publish(ctx, args.Topic, args.Data)
	}
	ctx = graph.WithOwner(ctx, "wish")
	var result graph.Effect
	var before graph.StateCell
	ref := graph.CellRef{Node: n.ID, Name: args.Name}
	if r.Action == "graph.write" {
		before, err = p.Read(ctx, ref)
		if err != nil {
			return err
		}
		if !before.Writable {
			return errors.New("state is no longer writable")
		}
		result, err = p.Write(ctx, graph.Write{Cell: ref, Value: args.Value, Expected: &before.Revision})
	} else {
		result, err = p.Invoke(ctx, graph.Action{Node: n.ID, Name: args.Name, Args: args.Args})
	}
	if result.UndoID == "" {
		return errors.Join(err, errors.New("missing rollback handle"))
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		if undoErr := p.Rollback(cleanup, result.UndoID); undoErr != nil {
			err = errors.Join(err, undoErr)
			return
		}
		if r.Action == "graph.write" {
			cell, readErr := p.Read(cleanup, ref)
			if readErr != nil || !sameJSON(cell.Value, before.Value) {
				err = errors.Join(err, readErr, errors.New("state restoration mismatch"))
			}
		}
	}()
	if err != nil {
		return err
	}
	if r.Action == "graph.write" {
		after, readErr := p.Read(ctx, ref)
		if readErr != nil {
			return readErr
		}
		if !sameJSON(after.Value, args.Value) {
			return errors.New("state verification failed")
		}
	} else if result.Value != nil && !json.Valid(result.Value) {
		return errors.New("invalid action result")
	}
	return nil
}
