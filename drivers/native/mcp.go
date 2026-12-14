package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"os"
	"os/signal"
	"strconv"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/vdp"
)

// The optional MCP frontend owns a private VDP session. It never connects to
// the user's Sidecar or accepts driver, process, memory or filesystem targets.
type scannerMCP struct {
	client  *vdp.Client
	undo    []string
	version string
	ready   bool
}

func scannerTools() []object {
	tool := func(name, desc string, props object, required ...string) object {
		schema := object{"type": "object", "properties": props, "additionalProperties": false}
		if len(required) > 0 {
			schema["required"] = required
		}
		return object{"name": name, "description": desc, "inputSchema": schema}
	}
	number := object{"type": "integer", "minimum": -2147483648, "maximum": 2147483647}
	return []object{
		tool("scan_fields", "Search four numeric fields in this disposable fixture. Exact requires value and resets candidates. The other modes refine the previous result without value.", object{
			"mode":  object{"type": "string", "enum": []string{"exact", "changed", "unchanged", "increased", "decreased"}},
			"value": number,
		}, "mode"),
		tool("verify_score", "Resolve the unique masked score anchor and check the live pointer chain in this fixture.", object{}),
		tool("set_score", "Change only this fixture's score and retain an undo receipt.", object{"score": number}, "score"),
		tool("undo_score", "Restore the latest score edit made in this session.", object{}),
		tool("export_score_recipe", "Return a deterministic schema-3 mod.toml for this score without writing a file.", object{"score": number}, "score"),
		tool("apply_score_recipe", "Apply only a canonical native score recipe to this fixture. Undo is available.", object{"toml": object{"type": "string", "maxLength": 1024}}, "toml"),
	}
}

func (s *scannerMCP) call(ctx context.Context, name string, args object) (object, error) {
	var action string
	ref := graph.CellRef{Node: "fixture", Name: "score"}
	var err error
	var effect graph.Effect
	switch name {
	case "scan_fields":
		action = "scan"
	case "verify_score":
		action = "scan.verify"
	case "export_score_recipe":
		action = "recipe.export"
	case "apply_score_recipe":
		if _, ok := args["toml"].(string); !ok || len(args) != 1 {
			return nil, errMCPParams
		}
		action = "recipe.apply"
	case "set_score":
		score, ok := int32Value(args["score"])
		if !ok || len(args) != 1 {
			return nil, errMCPParams
		}
		effect, err = s.client.Write(ctx, graph.Write{Cell: ref, Value: json.RawMessage(strconv.Itoa(score))})
	case "undo_score":
		if len(args) != 0 {
			return nil, errMCPParams
		}
		if len(s.undo) == 0 {
			return nil, errors.New("no score change to undo")
		}
		if err = s.client.Rollback(ctx, s.undo[len(s.undo)-1]); err != nil {
			return nil, err
		}
		s.undo = s.undo[:len(s.undo)-1]
		cell, e := s.client.Read(ctx, ref)
		if e != nil {
			return nil, e
		}
		return object{"score": cell.Value, "pending": len(s.undo)}, nil
	default:
		return nil, errMCPParams
	}
	if action != "" {
		data, e := json.Marshal(args)
		if e != nil {
			return nil, e
		}
		effect, err = s.client.Invoke(ctx, graph.Action{Node: "fixture", Name: action, Args: data})
	}
	if err != nil {
		var rpc *vdp.RPCError
		if errors.As(err, &rpc) && rpc.Code == -32602 {
			return nil, errMCPParams
		}
		return nil, err
	}
	switch name {
	case "set_score", "apply_score_recipe":
		if effect.UndoID == "" {
			return nil, errors.New("missing score receipt")
		}
		s.undo = append(s.undo, effect.UndoID)
		return object{"score": effect.Value, "pending": len(s.undo)}, nil
	case "export_score_recipe":
		return object{"toml": effect.Value}, nil
	default:
		var result object
		err = jsonv2.Unmarshal(effect.Value, &result)
		return result, err
	}
}

var errMCPParams = errors.New("invalid scanner arguments")

func rpcError(code int, message string) object {
	return object{"code": code, "message": message}
}

func (s *scannerMCP) dispatch(ctx context.Context, method string, params object) (object, object) {
	switch method {
	case "ping":
		return object{}, nil
	case "initialize":
		version, ok := params["protocolVersion"].(string)
		if !ok || s.version != "" {
			return nil, rpcError(-32602, "expected a protocol version on initial setup")
		}
		if version != "2025-06-18" && version != "2025-11-25" {
			version = "2025-11-25"
		}
		s.version = version
		return object{"protocolVersion": version, "capabilities": object{"tools": object{}},
			"serverInfo": object{"name": "voodoo-native-fixture", "version": "1.0.0"}}, nil
	}
	if !s.ready {
		return nil, rpcError(-32002, "initialize the MCP session first")
	}
	switch method {
	case "tools/list":
		return object{"tools": scannerTools()}, nil
	case "tools/call":
		for key := range params {
			if key != "name" && key != "arguments" && key != "_meta" {
				return nil, rpcError(-32602, "unknown tool parameter")
			}
		}
		name, _ := params["name"].(string)
		args := object{}
		if raw, exists := params["arguments"]; exists {
			var ok bool
			if args, ok = raw.(object); !ok {
				return nil, rpcError(-32602, "expected object arguments")
			}
		}
		result, err := s.call(ctx, name, args)
		if errors.Is(err, errMCPParams) {
			return nil, rpcError(-32602, errMCPParams.Error())
		}
		if err != nil {
			return object{"isError": true, "content": []object{{"type": "text", "text": err.Error()}}}, nil
		}
		text, err := json.Marshal(result)
		if err != nil {
			return nil, rpcError(-32603, "could not encode result")
		}
		return object{"structuredContent": result, "content": []object{{"type": "text", "text": string(text)}}}, nil
	default:
		return nil, rpcError(-32601, "unknown method")
	}
}

// Notifications must never trigger tools. Keep request IDs as raw JSON to
// preserve integers outside the range of float64 and reject duplicate keys.
func (s *scannerMCP) respond(ctx context.Context, line []byte) object {
	var req struct {
		Version string         `json:"jsonrpc"`
		ID      jsontext.Value `json:"id"`
		Method  string         `json:"method"`
		Params  object         `json:"params"`
	}
	reply := object{"jsonrpc": "2.0", "id": nil}
	if !json.Valid(line) {
		reply["error"] = rpcError(-32700, "invalid JSON")
		return reply
	}
	if jsonv2.Unmarshal(line, &req, jsonv2.RejectUnknownMembers(true)) != nil || req.Version != "2.0" || req.Method == "" {
		reply["error"] = rpcError(-32600, "invalid request")
		return reply
	}
	if len(req.ID) == 0 {
		if req.Method == "notifications/initialized" && s.version != "" {
			s.ready = true
		}
		return nil
	}
	if _, err := strconv.ParseInt(string(req.ID), 10, 64); len(req.ID) > 128 || err != nil && req.ID.Kind() != '"' {
		reply["error"] = rpcError(-32600, "invalid request ID")
		return reply
	}
	reply["id"] = json.RawMessage(req.ID)
	if strings.HasPrefix(req.Method, "notifications/") {
		reply["error"] = rpcError(-32600, "notifications must omit id")
		return reply
	}
	result, failure := s.dispatch(ctx, req.Method, req.Params)
	if failure != nil {
		reply["error"] = failure
	} else {
		reply["result"] = result
	}
	return reply
}

func runScannerMCP() (err error) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	cancelRead := context.AfterFunc(ctx, func() { _ = os.Stdin.Close() })
	defer cancelRead()
	self, err := os.Executable()
	if err != nil {
		return err
	}
	client, err := vdp.Start(ctx, self)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, client.Close()) }()
	s := scannerMCP{client: client}
	input := bufio.NewScanner(os.Stdin)
	input.Buffer(make([]byte, 4096), 64<<10)
	output := json.NewEncoder(os.Stdout)
	for input.Scan() {
		line := bytes.TrimSpace(input.Bytes())
		if len(line) == 0 {
			continue
		}
		if reply := s.respond(ctx, line); reply != nil {
			if err := output.Encode(reply); err != nil {
				return err
			}
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return input.Err()
}
