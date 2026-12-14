package mcp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
)

// Older clients pin the first 18 descriptions and schemas byte for byte.
// Build independent catalogs once, with the same names and ordering.
var legacyTools = sync.OnceValue(toolSchemas)

type schema = map[string]any

var currentTools = sync.OnceValue(func() []toolDef {
	str := schema{"type": "string"}
	obj := schema{"type": "object"}
	list := func(item schema) schema { return schema{"type": "array", "items": item} }
	object := func(props schema, required ...string) schema {
		s := schema{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	integer := func(lo, hi int64) schema { return schema{"type": "integer", "minimum": lo, "maximum": hi} }
	port := integer(0, 65535)
	pid := integer(1, 1<<32-1)
	priority := integer(-1<<31, 1<<31-1)
	tools := toolSchemas()
	for i := range tools {
		t := &tools[i]
		t.InputSchema["additionalProperties"] = false
		p := t.InputSchema["properties"].(schema)
		// Avoid repeating the same descriptions for every tool. Keep the
		// action-specific hints and the warning about closing a running app.
		for key, field := range p {
			switch key {
			case "port":
				p[key] = port
			case "url":
				p[key] = schema{"type": "string", "description": "HTTP(S) page."}
			case "app", "tab", "isolated", "running_only", "expression", "target", "deep", "include_prompt",
				"mod", "mod_id", "name", "script_path", "sidecar", "base64":
				delete(field.(schema), "description")
			}
		}
		switch t.Name {
		case "scan_apps":
			t.Description = "List local apps and CDP endpoints. Use running_only to narrow the result."
		case "attach_app":
			t.Description = "Attach to an app from scan_apps. Relaunch closes its running instance."
			p["relaunch"] = schema{"type": "boolean"}
		case "inspect_runtime":
			t.Description = "Inspect a tab. Choose probes and narrow DOM results with selector and depth."
			p["depth"] = integer(0, 10)
			p["duration_ms"] = integer(0, maxInspectDurMs)
		case "eval_in_app":
			t.Description = "Run JavaScript on the selected page. Side effects may be irreversible."
		case "apply_mod":
			t.Description = "Choose mod_path, code or script_path. For approved local driver recipes use app local and mod_path, then save the returned handle for rollback_mod."
			p["code"] = str
			p["mod_path"] = str
			p["lock"] = schema{"type": "boolean"}
		case "heal_mod":
			t.Description = "Check an installed mod's anchors and suggest repairs. Set include_prompt=false for a compact report."
		case "rollback_mod":
			t.Description = "Undo mod_id on an app. For local driver recipes use app local and the returned handle as mod_id."
		case "query_graph":
			t.Description = "Select nodes in an attached app. Omit app for local providers."
		case "diff_state", "manage_branches":
			p["scope"] = object(schema{
				"globals": list(str), "localStorage": list(str), "allLocalStorage": schema{"type": "boolean"},
				"indexedDB": list(obj), "wasm": list(obj), "cells": list(object(schema{"node": str, "name": str}, "node", "name")),
			})
			if t.Name == "manage_branches" {
				t.Description = "Use name for fork, checkout or merge, and from/to for diff. Set scope on the first call."
			}
		case "inspect_wire":
			t.Description = "Decode base64 Protobuf or MessagePack."
		case "inspect_wasm":
			t.Description = "Read sections and exports from base64 WebAssembly."
		case "manage_expose":
			p["config"] = object(schema{"port": port, "origins": list(str), "selectors": list(str), "actions": list(str), "topics": list(str)})
		case "compile_wish":
			t.Description = "Preview a static mod manifest. A local vdp.invoke recipe needs driver, recipe.apply as name, args and any required backend."
			p["spec"] = object(schema{
				"id": str, "target": str, "priority": priority,
				"action": schema{"type": "string", "enum": []string{"graph.write", "graph.invoke", "bus.publish", "vdp.invoke"}},
				"driver": schema{"type": "string", "enum": []string{"native", "gfx", "vm", "net"}}, "backend": str,
				"name": str, "selector": str, "topic": str, "args": schema{}, "expect": schema{}, "value": schema{},
				"snapshot": list(obj), "diff": obj,
			}, "id", "target", "action")
		case "capture_trace":
			t.Description = "Start a filtered trace, snapshot it or stop. Window is in nanoseconds. Use CLI export for large traces."
			p["config"] = object(schema{"sources": list(str), "topics": list(str), "window": integer(0, 60_000_000_000), "capacity": integer(0, 8192)})
		case "uia_action":
			t.Description = "Choose a PID and exactly one node or selector. set-value requires a string. Invoke may be irreversible."
			p["pid"] = pid
		case "manage_watch":
			t.Description = "Use app for start, stop or remove. Start needs absolute paths in config.mods. Remove needs name."
			mod := object(schema{"id": str, "path": str, "priority": priority, "locked": schema{"type": "boolean"}}, "path")
			p["config"] = object(schema{
				"target": str, "tab": str, "pid": integer(0, 1<<32-1), "port": port,
				"mods": schema{"type": "array", "items": mod, "minItems": 1, "maxItems": 64},
			}, "mods")
		case "manage_packages":
			t.Description = "Initialize, pack, verify or pull a locked package. Pull requires a new destination directory in dest."
		case "compile_blueprint":
			p["spec"] = object(schema{
				"id": str, "target": str, "priority": priority,
				"nodes": schema{"type": "array", "items": obj, "minItems": 2, "maxItems": 128},
				"edges": schema{"type": "array", "items": obj, "maxItems": 256},
			}, "id", "target", "nodes", "edges")
		}
	}
	return tools
})

// Check the subset used by this catalog before resolving a target or starting
// a sidecar. Keep opaque payloads as JSON so large integers survive dispatch.
func checkValue(path string, raw json.RawMessage, rule schema) error {
	switch rule["type"] {
	case "object":
		if raw[0] != '{' {
			return fmt.Errorf("%s must be an object", path)
		}
		props, ok := rule["properties"].(schema)
		if !ok {
			return nil
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			return fmt.Errorf("invalid %s object", path)
		}
		required, _ := rule["required"].([]string)
		for _, key := range required {
			if fields[key] == nil {
				return fmt.Errorf("%s requires %s", path, key)
			}
		}
		for key, v := range fields {
			sub, ok := props[key].(schema)
			if !ok {
				return fmt.Errorf("unknown field in %s. Check tools/list for accepted fields", path)
			}
			if err := checkValue(path+"."+key, v, sub); err != nil {
				return err
			}
		}
		if fields["action"] != nil {
			return checkAction(path, fields)
		}
	case "array":
		if raw[0] != '[' {
			return fmt.Errorf("%s must be an array", path)
		}
		dec := json.NewDecoder(bytes.NewReader(raw))
		if _, err := dec.Token(); err != nil {
			return fmt.Errorf("invalid %s array", path)
		}
		var v json.RawMessage
		n := 0
		for dec.More() {
			n++
			if hi, ok := rule["maxItems"].(int); ok && n > hi {
				return fmt.Errorf("%s allows at most %d entries", path, hi)
			}
			if err := dec.Decode(&v); err != nil {
				return fmt.Errorf("invalid %s entry", path)
			}
			if err := checkValue(path+"[]", v, rule["items"].(schema)); err != nil {
				return err
			}
		}
		if lo, ok := rule["minItems"].(int); ok && n < lo {
			return fmt.Errorf("%s needs at least %d entries", path, lo)
		}
	case "string":
		var value string
		if raw[0] != '"' || json.Unmarshal(raw, &value) != nil {
			return fmt.Errorf("%s must be a string", path)
		}
		if strings.TrimSpace(value) == "" && path != "uia_action.value" {
			return fmt.Errorf("%s cannot be blank. Omit optional fields instead", path)
		}
		if path == "inspect_runtime.probes[]" {
			value = strings.ToLower(strings.TrimSpace(value))
		}
		if options, ok := rule["enum"].([]string); ok && !slices.Contains(options, value) {
			return fmt.Errorf("%s must be one of %s", path, strings.Join(options, ", "))
		}
	case "integer":
		v, err := strconv.ParseInt(string(raw), 10, 64)
		lo, hi := rule["minimum"].(int64), rule["maximum"].(int64)
		// Historical callers can request a longer capture. The handler caps it.
		if err != nil || v < lo || v > hi && path != "inspect_runtime.duration_ms" {
			return fmt.Errorf("%s must be an integer in %d..%d", path, lo, hi)
		}
	case "boolean":
		if raw[0] != 't' && raw[0] != 'f' {
			return fmt.Errorf("%s must be a boolean", path)
		}
	}
	return nil
}

// Action-specific requirements cannot be expressed by a single required list.
func checkAction(path string, fields map[string]json.RawMessage) error {
	var action string
	if err := json.Unmarshal(fields["action"], &action); err != nil {
		return fmt.Errorf("%s needs a string action", path)
	}
	if fields["config"] != nil && action != "start" {
		return fmt.Errorf("%s accepts config only for start", path)
	}
	if path == "uia_action" {
		if (fields["node"] == nil) == (fields["selector"] == nil) {
			return fmt.Errorf("uia_action needs one node or one selector")
		}
		if (action == "set-value") != (fields["value"] != nil) {
			return fmt.Errorf("uia_action requires value only for set-value")
		}
	}
	var required []string
	switch path + "." + action {
	case "diff_state.compare", "manage_branches.diff":
		required = []string{"from", "to"}
	case "diff_state.capture", "diff_state.drop", "manage_branches.fork", "manage_branches.checkout", "manage_branches.merge":
		required = []string{"name"}
	case "manage_watch.start":
		required = []string{"app", "config"}
	case "manage_watch.remove":
		required = []string{"app", "name"}
	case "manage_watch.stop":
		required = []string{"app"}
	case "manage_packages.pull":
		required = []string{"dest"}
	case "compile_wish.spec.bus.publish":
		required = []string{"topic", "value"}
	case "compile_wish.spec.graph.write":
		required = []string{"name", "value"}
	case "compile_wish.spec.graph.invoke":
		required = []string{"name"}
	case "compile_wish.spec.vdp.invoke":
		required = []string{"name", "driver", "args"}
	}
	for _, key := range required {
		if fields[key] == nil {
			return fmt.Errorf("%s %s requires %s", path, action, key)
		}
	}
	return nil
}

func validateArguments(name string, args json.RawMessage) error {
	tools := currentTools()
	i := slices.IndexFunc(tools, func(t toolDef) bool { return t.Name == name })
	if i < 0 {
		return fmt.Errorf("unknown tool. Call tools/list for available names")
	}
	return checkValue(name, args, tools[i].InputSchema)
}
