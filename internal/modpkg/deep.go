package modpkg

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"voodoo/internal/diff"
	"voodoo/internal/graph"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

//go:embed deep.js
var deepJS string

type DeepRequest struct {
	Target, Tab, Name string
	Anchors           Anchors
	Checks            []AnchorCheck
}

type Reference struct {
	nodes     []graph.Node
	selectors map[string]graph.NodeID
	functions map[string]diff.JSAnchor
}

func (ref *Reference) Compare(ctx context.Context, evaluate func(context.Context, string) (json.RawMessage, error), anchors Anchors, checks []AnchorCheck) error {
	if len(anchors.Selectors)+len(anchors.Globals)+len(anchors.Bridges) > 128 {
		return errors.New("deep matching is limited to 128 declared anchors")
	}
	search := slices.ContainsFunc(checks, func(c AnchorCheck) bool { return !c.OK })
	args, err := json.Marshal([]any{anchors, search})
	if err != nil {
		return err
	}
	data, err := evaluate(ctx, "("+deepJS+")(..."+string(args)+")")
	if err != nil {
		return err
	}
	var state struct {
		Nodes     []graph.Node
		Selectors map[string]graph.NodeID
		Names     map[graph.NodeID]string
		Functions map[string]string
	}
	if len(data) > 4<<20 || json.Unmarshal(data, &state) != nil || len(state.Nodes) > 2048 {
		return errors.New("invalid or oversized anchor snapshot")
	}
	if !search {
		ref.nodes, ref.selectors = state.Nodes, state.Selectors
		ref.functions = make(map[string]diff.JSAnchor)
		for name, source := range state.Functions {
			if shape, err := diff.FingerprintJS(source); err == nil {
				ref.functions[name] = shape
			}
		}
		return nil
	}
	for i := range checks {
		c := &checks[i]
		if c.OK {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		var candidate string
		err := diff.ErrNoMatch
		if c.Kind == "selector" {
			if id := ref.selectors[c.Target]; id != "" {
				var n graph.Node
				n, err = diff.DeepHeal(ref.nodes, state.Nodes, id)
				if err == nil {
					candidate = state.Names[n.ID]
				}
			}
		} else if shape, ok := ref.functions[c.Target]; ok {
			prefix := c.Target[:strings.LastIndexByte(c.Target, '.')+1]
			matches := make(map[string]string)
			for name, source := range state.Functions {
				if name[:strings.LastIndexByte(name, '.')+1] == prefix {
					matches[name] = source
				}
			}
			candidate, err = shape.Match(matches)
		}
		if err != nil || candidate == "" || len(candidate) > 2048 {
			c.Detail += " (no unique structural match)"
			continue
		}
		c.Structural = candidate
		c.Candidates = append([]string{candidate}, slices.DeleteFunc(c.Candidates, func(s string) bool { return s == candidate })...)
	}
	return nil
}

func deepChecks(ctx context.Context, id, app string, insp *target.InspectResult, anchors Anchors, checks []AnchorCheck) ([]AnchorCheck, error) {
	sc, _, err := sidecar.Ensure(ctx, 0)
	if err != nil {
		return nil, err
	}
	result, err := sidecar.Call(ctx, sc, "heal.deep", DeepRequest{Target: target.SessionKey(app, insp.Isolated), Tab: insp.Page.ID, Name: id, Anchors: anchors, Checks: checks})
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(result, &checks)
	return checks, err
}
