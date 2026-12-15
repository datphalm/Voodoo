package main

import (
	"io"

	sdk "voodoo/sdk/vdp/go"
)

// --stdio serves an in-memory lamp. The default command remains a host for
// the separate fixture drivers. Each connection gets a fresh state and journal.
func serveLamp(in io.Reader, out io.Writer, events bool) error {
	var l lamp
	methods := []string{"graph.query", "state.read", "state.write", "rollback"}
	if !events {
		return sdk.Serve(in, out, "demo", methods, l.handle, l.undo.Restore)
	}
	w := watches{lamp: &l, out: out, active: make(map[string]bool)}
	methods = append(methods, "state.subscribe", "state.unsubscribe")
	return sdk.Serve(in, out, "demo", methods, w.dispatch, func() error {
		clear(w.active)
		return l.undo.Restore()
	})
}

type lamp struct {
	power    bool
	revision uint64
	undo     sdk.Journal
}

func lampCell(p sdk.Object) bool {
	return len(p) == 2 && p["node"] == "lamp" && p["name"] == "power"
}

func (l *lamp) handle(method string, p sdk.Object) (any, error) {
	state := sdk.Object{"name": "power", "writable": true, "value": l.power, "revision": l.revision}
	switch method {
	case "graph.query":
		return []sdk.Object{{"id": "lamp", "provider": "demo", "kind": "vdp", "role": "switch", "name": "Lamp", "revision": l.revision, "cells": []sdk.Object{state}}}, nil
	case "state.read":
		if lampCell(p) {
			return state, nil
		}
	case "state.write":
		ref, _ := p["cell"].(sdk.Object)
		value, ok := p["value"].(bool)
		rev, conditional := p["expected"]
		if !ok || !lampCell(ref) || (!conditional && len(p) != 2) || (conditional && (len(p) != 3 || rev != float64(l.revision))) {
			break
		}
		before := l.power
		id, err := l.undo.Save(func() error { l.power = before; l.revision++; return nil })
		if err != nil {
			return nil, err
		}
		l.power = value
		l.revision++
		return sdk.Object{"undoId": id, "value": value}, nil
	case "rollback":
		if id, ok := p["undoId"].(string); ok && len(p) == 1 {
			return l.undo.Rollback(id)
		}
	default:
		return nil, sdk.Unsupported
	}
	return nil, sdk.Invalid
}
