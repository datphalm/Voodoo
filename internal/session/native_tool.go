package session

import (
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"reflect"
	"strconv"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

// A trusted connection grants access to the fixture's fixed diagnostics.
// Clearing or replacing that connection also invalidates its private receipts.
// All accesses, including disconnect, are serialized by host.mu.
type nativeScanner struct {
	client   *vdp.Client
	readOnly bool
	undo     []string
}

var errNativeArgs = errors.New("invalid native scanner arguments")

// NativeToolRequest is shared by MCP and control dispatch, so an authenticated
// control request cannot broaden a tool into an arbitrary graph operation.
func NativeToolRequest(name string, args json.RawMessage) (Request, error) {
	var fields map[string]json.RawMessage
	if len(args) > 8192 || jsonv2.Unmarshal(args, &fields) != nil || fields == nil {
		return Request{}, errNativeArgs
	}
	int32Field := func(name string) bool {
		_, err := strconv.ParseInt(string(fields[name]), 10, 32)
		return err == nil
	}
	ok := false
	switch name {
	case "scan_fields":
		var mode string
		if json.Unmarshal(fields["mode"], &mode) != nil {
			return Request{}, errNativeArgs
		}
		switch mode {
		case "exact":
			ok = len(fields) == 2 && int32Field("value")
		case "changed", "unchanged", "increased", "decreased":
			ok = len(fields) == 1
		}
	case "set_score", "export_score_recipe":
		ok = len(fields) == 1 && int32Field("score")
	case "verify_score", "undo_score":
		ok = len(fields) == 0
	case "apply_score_recipe":
		var doc string
		ok = len(fields) == 1 && json.Unmarshal(fields["toml"], &doc) == nil && len(doc) > 0 && len(doc) <= 1024
	}
	if !ok {
		return Request{}, errNativeArgs
	}
	return Request{Target: "local", Name: name, Value: args}, nil
}

func (w *workspace) nativeTool(ctx context.Context, r Request) (any, error) {
	expected, err := NativeToolRequest(r.Name, r.Value)
	if err != nil || !reflect.DeepEqual(r, expected) {
		return nil, errNativeArgs
	}
	s := &w.scanner
	if w.id != "local" || s.client == nil || s.client != w.vdp["native"] {
		return nil, errors.New("no authorized local native fixture connected")
	}
	// Read-only commands are deliberately limited to this connection. They
	// may inspect a mod-owned fixture without acquiring its mutation rights.
	switch r.Name {
	case "scan_fields", "verify_score", "export_score_recipe":
		action := "scan"
		if r.Name == "verify_score" {
			action = "scan.verify"
		} else if r.Name == "export_score_recipe" {
			action = "recipe.export"
		}
		result, err := s.client.Invoke(ctx, graph.Action{Node: "fixture", Name: action, Args: r.Value})
		if err != nil {
			return nil, err
		}
		if action == "recipe.export" {
			return map[string]json.RawMessage{"toml": result.Value}, nil
		}
		if action == "scan.verify" {
			// The host exposes the verification result without a heap offset.
			var verified struct {
				Matches  int   `json:"matches"`
				Verified bool  `json:"verified"`
				Score    int32 `json:"score"`
			}
			if json.Unmarshal(result.Value, &verified) != nil || !verified.Verified || verified.Matches != 1 {
				return nil, errors.New("invalid native fixture verification")
			}
			return verified, nil
		}
		return result.Value, nil
	}
	if s.readOnly {
		return nil, errors.New("undo the active native mod before editing its score")
	}
	ctx = graph.WithOwner(ctx, "native scanner")
	ref := graph.CellRef{Node: "native/fixture", Name: "score"}
	if r.Name == "undo_score" {
		n := len(s.undo)
		if n == 0 {
			return nil, errors.New("no scanner score change to undo")
		}
		if err := w.graph.Rollback(ctx, s.undo[n-1]); err != nil {
			return nil, err
		}
		s.undo = s.undo[:n-1]
		cell, err := w.graph.Read(ctx, ref)
		if err != nil {
			return nil, err
		}
		return map[string]any{"score": cell.Value, "pending": len(s.undo)}, nil
	}
	var effect graph.Effect
	switch r.Name {
	case "set_score":
		var args struct{ Score int32 }
		if err := json.Unmarshal(r.Value, &args); err != nil {
			return nil, errNativeArgs
		}
		effect, err = w.graph.Write(ctx, graph.Write{Cell: ref, Value: raw(args.Score)})
	case "apply_score_recipe":
		effect, err = w.graph.Invoke(ctx, graph.Action{Node: ref.Node, Name: "recipe.apply", Args: r.Value})
	default:
		return nil, errNativeArgs
	}
	if err != nil {
		return nil, err
	}
	if effect.UndoID == "" {
		return nil, errors.New("missing native fixture undo receipt")
	}
	s.undo = append(s.undo, effect.UndoID)
	return map[string]any{"score": effect.Value, "pending": len(s.undo)}, nil
}
