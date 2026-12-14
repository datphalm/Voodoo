package main

import (
	"os"

	"voodoo/sdk/vdp/go"
)

func main() {
	type obj = vdp.Object
	power, rev := false, 0
	var undo vdp.Journal
	handle := func(method string, p obj) (any, error) {
		cell := obj{"name": "power", "value": power, "writable": true, "revision": rev}
		switch method {
		case "graph.query":
			return []obj{{"id": "lamp", "kind": "vdp", "provider": "demo", "name": "Lamp", "role": "switch", "cells": []obj{cell}, "revision": rev}}, nil
		case "state.read":
			if len(p) == 2 && p["node"] == "lamp" && p["name"] == "power" {
				return cell, nil
			}
		case "state.write":
			ref, _ := p["cell"].(obj)
			value, ok := p["value"].(bool)
			expected, has := p["expected"]
			if ok && len(ref) == 2 && ref["node"] == "lamp" && ref["name"] == "power" &&
				(!has && len(p) == 2 || len(p) == 3 && expected == float64(rev)) {
				before := power
				id, err := undo.Save(func() error { power = before; rev++; return nil })
				if err != nil {
					return nil, err
				}
				power, rev = value, rev+1
				return obj{"undoId": id, "value": power}, nil
			}
		case "rollback":
			if id, ok := p["undoId"].(string); ok && len(p) == 1 {
				return undo.Rollback(id)
			}
		default:
			return nil, vdp.Unsupported
		}
		return nil, vdp.Invalid
	}
	methods := []string{"graph.query", "state.read", "state.write", "rollback"}
	if vdp.Serve(os.Stdin, os.Stdout, "demo", methods, handle, undo.Restore) != nil {
		os.Exit(1)
	}
}
