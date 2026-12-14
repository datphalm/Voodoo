package mcp

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"

	"voodoo/internal/pkgmgr"
	"voodoo/internal/session"
	"voodoo/internal/studio"
	"voodoo/internal/wish"
)

func runtimeSchemas() []toolDef {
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
	score := map[string]any{"type": "integer", "minimum": int64(-1 << 31), "maximum": int64(1<<31 - 1)}
	scoreArgs := func() map[string]any { return schema(false, map[string]any{"score": score}, "score") }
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
		{"scan_fields", "Search four declared fields in a connected native fixture. Exact requires value. Other modes refine the last scan.", schema(false, map[string]any{"mode": enum("exact", "changed", "unchanged", "increased", "decreased"), "value": score}, "mode")},
		{"verify_score", "Verify the connected fixture's score and read its value.", schema(false, nil)},
		{"set_score", "Set the connected fixture's score with undo.", scoreArgs()},
		{"undo_score", "Undo the latest scanner edit on this native connection.", schema(false, nil)},
		{"export_score_recipe", "Export a score recipe as TOML without writing a file.", scoreArgs()},
		{"apply_score_recipe", "Apply a canonical score recipe to the connected fixture.", schema(false, map[string]any{"toml": map[string]any{"type": "string", "maxLength": 1024}}, "toml")},
	}
}

// The caller has checked the selected tool schema before dispatch.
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
	if json.Unmarshal(args, &a) != nil {
		return nil, nil, "invalid " + name + " arguments (check types and base64 encoding)"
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
		op = "uia." + r.Action
	case "manage_watch":
		op = "watch." + r.Action
	case "manage_packages":
		ref := pkgmgr.PackageRef{Source: a.PackageSource, SHA256: a.SHA256}
		if ref.SHA256 != "" {
			if _, err := hex.DecodeString(ref.SHA256); len(ref.SHA256) != 64 || err != nil {
				return nil, nil, "manage_packages sha256 requires 64 hexadecimal digits"
			}
			if r.Action != "pull" && r.Action != "verify" {
				return nil, nil, "manage_packages accepts sha256 only for verify or pull"
			}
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
		// A supplied graph or a bus message needs no session or process.
		if r.Target == "" {
			var spec wish.Spec
			if err := json.Unmarshal(a.Spec, &spec); err != nil {
				return nil, nil, "invalid compile_wish spec"
			}
			if spec.Snapshot != nil || spec.Diff != nil || spec.Action == "bus.publish" || spec.Action == "vdp.invoke" {
				bundle, err := wish.Compile(ctx, spec, nil)
				if err != nil {
					return nil, err, ""
				}
				return map[string]string{"manifest": string(bundle.Manifest)}, nil, ""
			}
		}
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
	if op == "graph.query" && err == nil {
		nodes, err := driverGraph(out)
		return nodes, err, ""
	}
	if op == "expose.start" && err == nil {
		var info struct {
			URL string `json:"url"`
		}
		err = json.Unmarshal(out, &info)
		return info, err, ""
	}
	return out, err, ""
}
