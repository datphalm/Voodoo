package main

import (
	"io"
	"strings"

	sdk "voodoo/sdk/vdp/go"
)

// This driver has exactly one event, so evaluate the filter once when
// subscribing. Dispatch and publication share the same goroutine.
type watches struct {
	*lamp
	out      io.Writer
	active   map[string]bool
	sequence uint64
}

func matchPower(filter sdk.Object) (bool, error) {
	selector, ok := filter["selector"].(sdk.Object)
	if !ok {
		return false, sdk.Invalid
	}
	match := true
	for k, v := range selector {
		switch k {
		case "provider":
			match = match && (v == "" || v == "demo")
		case "kind":
			match = match && (v == "" || v == "vdp")
		case "css":
			match = match && (v == "" || v == "*" || v == "switch" || v == "switch[kind=vdp]")
		case "attributes":
			attrs, ok := v.(sdk.Object)
			match = match && ok && len(attrs) == 0
		default:
			match = false
		}
	}
	for key, raw := range filter {
		if key == "selector" {
			continue
		}
		items, ok := raw.([]any)
		if !ok || key != "topics" && key != "cells" {
			return false, sdk.Invalid
		}
		found := len(items) == 0
		for _, item := range items {
			if key == "topics" {
				topic, _ := item.(string)
				if topic == "" {
					return false, sdk.Invalid
				}
				prefix, wild := strings.CutSuffix(topic, "*")
				found = found || topic == "lamp.power" || wild && strings.HasPrefix("lamp.power", prefix)
			} else {
				ref, _ := item.(sdk.Object)
				node, _ := ref["node"].(string)
				name, _ := ref["name"].(string)
				if node == "" || name == "" || len(ref) != 2 {
					return false, sdk.Invalid
				}
				found = found || lampCell(ref)
			}
		}
		match = match && found
	}
	return match, nil
}

func (w *watches) dispatch(method string, p sdk.Object) (any, error) {
	if method == "state.subscribe" || method == "state.unsubscribe" {
		id, _ := p["id"].(string)
		_, ok := w.active[id]
		if id == "" || len(id) > 128 {
			return nil, sdk.Invalid
		}
		if method == "state.unsubscribe" {
			if !ok || len(p) != 1 {
				return nil, sdk.Invalid
			}
			delete(w.active, id)
			return sdk.Object{}, nil
		}
		filter, _ := p["filter"].(sdk.Object)
		if ok || len(w.active) >= 64 || len(p) != 2 {
			return nil, sdk.Invalid
		}
		matched, err := matchPower(filter)
		if err != nil {
			return nil, err
		}
		w.active[id] = matched
		return sdk.Object{}, nil
	}
	result, err := w.handle(method, p)
	if err != nil || method != "state.write" && method != "rollback" {
		return result, err
	}
	w.sequence++
	state, _ := w.handle("state.read", sdk.Object{"node": "lamp", "name": "power"})
	event := sdk.Object{"sequence": w.sequence, "topic": "lamp.power", "node": "lamp", "cell": "power", "data": state}
	for id, match := range w.active {
		if match {
			if err := sdk.Emit(w.out, id, event); err != nil {
				return nil, err
			}
		}
	}
	return result, nil
}
