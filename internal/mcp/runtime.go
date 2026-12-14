package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"voodoo/internal/pkgmgr"
	"voodoo/internal/session"
	"voodoo/internal/studio"
)

var runtimeSchemas = sync.OnceValue(func() []toolDef {
	str := map[string]any{"type": "string"}
	obj := map[string]any{"type": "object"}
	enum := func(values ...string) any { return map[string]any{"type": "string", "enum": values} }
	schema := func(target bool, fields map[string]any, required ...string) map[string]any {
		if fields == nil {
			fields = map[string]any{}
		}
		if target {
			fields["app"] = map[string]any{"type": "string", "description": "Attached app ID. Omit for local providers."}
			fields["isolated"] = map[string]any{"type": "boolean"}
			fields["tab"] = str
		}
		s := map[string]any{"type": "object", "properties": fields, "additionalProperties": false}
		if len(required) > 0 {
			s["required"] = required
		}
		return s
	}
	state := func(actions ...string) map[string]any {
		return schema(true, map[string]any{"action": enum(actions...), "name": str, "from": str, "to": str, "scope": obj}, "action")
	}
	data := map[string]any{"type": "string", "description": "Base64-encoded bytes."}
	return []toolDef{
		{"query_graph", "Query semantic nodes in a connected workspace.", schema(true, map[string]any{"selector": str, "kind": enum("cdp", "vdp", "uia"), "provider": str, "attributes": obj})},
		{"inspect_vdp", "List negotiated VDP v1 drivers and capabilities.", schema(true, nil)},
		{"diff_state", "Capture or drop a named snapshot, or compare two snapshots by from and to.", state("capture", "compare", "drop")},
		{"manage_branches", "Operate on live state branches. Set scope on the first call only.", state("list", "fork", "checkout", "checkpoint", "rewind", "diff", "merge")},
		{"inspect_wire", "Decode a Protobuf or MessagePack payload without modifying it.", schema(false, map[string]any{"base64": data, "format": enum("protobuf", "msgpack"), "encoding": enum("auto", "identity", "gzip", "zlib", "deflate", "permessage-deflate")}, "base64", "format")},
		{"inspect_wasm", "Inspect the sections and exports of a WebAssembly module.", schema(false, map[string]any{"base64": data}, "base64")},
		{"manage_expose", "Manage a scoped loopback gateway. Credentials remain local to the CLI.", schema(true, map[string]any{"action": enum("start", "status", "stop"), "config": obj}, "action")},
		{"compile_wish", "Compile a structured intent against a live or supplied graph into a static manifest.", schema(true, map[string]any{"spec": obj}, "spec")},
		{"studio_status", "Check the local Studio endpoint without disclosing credentials.", schema(false, nil)},
		{"doctor_report", "Return redacted session diagnostics.", schema(false, nil)},
		{"capture_trace", "Start a bounded trace, take a snapshot, or stop and export.", schema(true, map[string]any{"action": enum("start", "snapshot", "stop"), "config": obj}, "action")},
		{"inspect_shaders", "Inspect canvases, draw counts, shaders and uniforms on one attached page.", schema(true, nil, "app")},
		{"uia_action", "Use one native control in an explicitly chosen process. Invoke may be irreversible.", schema(true, map[string]any{"pid": map[string]any{"type": "integer", "minimum": 1}, "node": str, "selector": str, "action": enum("invoke", "set-value", "toggle", "select", "remove-from-selection"), "value": str}, "pid", "action")},
		{"manage_watch", "Start or stop a package watch, inspect its state or remove a mod. Use absolute package paths in config.mods.", schema(true, map[string]any{"action": enum("start", "status", "stop", "remove"), "config": obj, "name": str}, "action")},
		{"manage_packages", "Initialize, pack, verify or install a locked package without activating it.", schema(false, map[string]any{"action": enum("init", "pack", "verify", "pull"), "source": str, "dest": str, "sha256": str, "name": str}, "action", "source")},
		{"compile_blueprint", "Compile a bounded node graph into a validated schema 3 manifest.", schema(false, map[string]any{"spec": obj}, "spec")},
	}
})

func runtimeTool(ctx context.Context, name string, args json.RawMessage) (any, error, string) {
	var a struct {
		session.Request
		App              string
		PackageSource    string `json:"source"`
		Dest, SHA256     string
		Isolated         bool
		Base64           []byte
		Format, Encoding string
		Spec             json.RawMessage
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil || fields == nil || json.Unmarshal(args, &a) != nil {
		return nil, nil, "invalid " + name + " arguments"
	}
	tools := runtimeSchemas()
	i := slices.IndexFunc(tools, func(t toolDef) bool { return t.Name == name })
	if i < 0 {
		return nil, nil, "unknown tool: " + name
	}
	schema := tools[i].InputSchema
	props := schema["properties"].(map[string]any)
	for key := range fields {
		if props[key] == nil {
			return nil, nil, "unknown " + name + " argument " + key
		}
		if rule, ok := props[key].(map[string]any); ok {
			if options, ok := rule["enum"].([]string); ok {
				var v string
				if json.Unmarshal(fields[key], &v) != nil || !slices.Contains(options, v) {
					return nil, nil, "invalid " + name + " " + key
				}
			}
		}
	}
	if required, ok := schema["required"].([]string); ok {
		for _, key := range required {
			if len(fields[key]) == 0 || string(fields[key]) == "null" {
				return nil, nil, name + " requires " + key
			}
		}
	}
	r := a.Request
	r.Target = session.TargetKey(strings.TrimSpace(a.App), a.Isolated)
	var op string
	switch name {
	case "capture_trace":
		op = "trace." + r.Action
	case "inspect_shaders":
		op = "shader.inspect"
	case "uia_action":
		if r.PID == 0 || r.Action == "set-value" && len(r.Value) == 0 {
			return nil, nil, "uia_action requires a positive pid and set-value requires value"
		}
		op = "uia." + r.Action
	case "manage_watch":
		op = "watch." + r.Action
	case "manage_packages":
		ref := pkgmgr.PackageRef{Source: a.PackageSource, SHA256: a.SHA256}
		if ref.Source == "" {
			return nil, nil, "empty package source"
		}
		var result any
		var err error
		switch r.Action {
		case "init":
			result, err = pkgmgr.Init(ctx, ref.Source, r.Name)
		case "pack":
			result, err = pkgmgr.Pack(ctx, ref.Source, a.Dest)
		case "verify":
			result, err = pkgmgr.Verify(ctx, ref)
		case "pull":
			result, err = session.Pull(ctx, ref, a.Dest)
		}
		return result, err, ""
	case "compile_blueprint":
		manifest, err := studio.CompileBlueprint(a.Spec)
		return map[string]string{"manifest": string(manifest)}, err, ""
	case "query_graph":
		op = "graph.query"
	case "inspect_vdp":
		op = "vdp.list"
	case "diff_state":
		op = "diff." + r.Action
	case "manage_branches":
		op = "branch." + r.Action
	case "manage_expose":
		op = "expose." + r.Action
	case "compile_wish":
		op = "wish.compile"
		r.Config = a.Spec
	case "studio_status":
		op = "studio.status"
	case "doctor_report":
		out, err := session.Doctor(ctx)
		return out, err, ""
	case "inspect_wire", "inspect_wasm":
		if name == "inspect_wasm" {
			a.Format = "wasm"
		} else if a.Encoding == "" {
			a.Encoding = "auto"
		}
		out, err := session.Inspect(a.Format, a.Encoding, a.Base64)
		return out, err, ""
	default:
		return nil, errors.ErrUnsupported, ""
	}
	out, err := session.Do(ctx, op, r)
	if op == "expose.start" && err == nil {
		var info struct {
			URL string `json:"url"`
		}
		err = json.Unmarshal(out, &info)
		return info, err, ""
	}
	return out, err, ""
}
