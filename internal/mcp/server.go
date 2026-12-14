package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/modpkg"
	"voodoo/internal/sandbox"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/studio"
	"voodoo/internal/target"
)

const (
	maxScanTokenBytes = 4 * 1024 * 1024
	maxToolTextBytes  = 32 * 1024
	maxInspectDurMs   = 30000
)

type AppResolver func(ctx context.Context, query string) (target.App, error)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type toolDef struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

type textContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type callToolResult struct {
	StructuredContent json.RawMessage `json:"structuredContent,omitempty"`
	Content           []textContent   `json:"content"`
	IsError           bool            `json:"isError,omitempty"`
}

func Serve(ctx context.Context, in io.Reader, out io.Writer, drv target.Driver, resolve AppResolver) error {
	if drv == nil || resolve == nil {
		return errors.New("mcp server requires driver and app resolver")
	}

	send := json.NewEncoder(out).Encode

	reader := bufio.NewReaderSize(in, 64<<10)
	var protocol string
	for {
		line, err := readRequest(reader)
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if len(line) > maxScanTokenBytes {
			if err := send(rpcResponse{JSONRPC: "2.0", Error: &rpcError{-32600, "request exceeds 4 MiB. Use a file path for large scripts"}}); err != nil {
				return err
			}
			continue
		}
		line = bytes.TrimSpace(line)
		if len(line) == 0 {
			continue
		}

		var req rpcRequest
		// Decode with exact field names and reject duplicate keys, including
		// nested arguments. Older clients may omit jsonrpc.
		decodeErr := jsonv2.Unmarshal(line, &req)
		kind := jsontext.Value(req.ID).Kind()
		if decodeErr != nil || req.Method == "" || (req.JSONRPC != "" && req.JSONRPC != "2.0") || (len(req.ID) > 0 && kind != '"' && kind != '0') {
			failure := &rpcError{-32600, "expected a JSON-RPC 2.0 request with a method and a string or numeric ID"}
			if decodeErr != nil && !json.Valid(line) {
				failure = &rpcError{-32700, "parse error. Send one JSON object per line"}
			}
			if err := send(rpcResponse{JSONRPC: "2.0", Error: failure}); err != nil {
				return err
			}
			continue
		}

		id := bytes.TrimSpace(req.ID)
		if len(id) == 0 || strings.HasPrefix(req.Method, "notifications/") {
			continue
		}

		res, rpcErr := dispatch(ctx, req, drv, resolve, &protocol)
		resp := rpcResponse{JSONRPC: "2.0", ID: id}
		if rpcErr != nil {
			resp.Error = rpcErr
		} else {
			resp.Result = res
		}
		if err := send(resp); err != nil {
			return err
		}
	}
}

// Drain an oversized line without retaining its tail or dropping the next
// request. The first fragment aliases the reader until the next ReadLine.
func readRequest(r *bufio.Reader) ([]byte, error) {
	line, more, err := r.ReadLine()
	if !more || err != nil {
		return line, err
	}
	buf := bytes.Clone(line)
	for more {
		line, more, err = r.ReadLine()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if len(buf) <= maxScanTokenBytes {
			buf = append(buf, line...)
		}
	}
	return buf, nil
}

func dispatch(ctx context.Context, req rpcRequest, drv target.Driver, resolve AppResolver, protocol *string) (any, *rpcError) {
	if len(req.Params) > 0 && jsontext.Value(req.Params).Kind() != '{' {
		return nil, &rpcError{-32602, "MCP params must be an object"}
	}
	switch req.Method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		if len(req.Params) > 0 && jsonv2.Unmarshal(req.Params, &p) != nil {
			return nil, &rpcError{-32602, "initialize expects a string protocolVersion"}
		}
		*protocol = "2025-06-18"
		switch p.ProtocolVersion {
		case "2024-11-05", "2025-03-26":
			*protocol = p.ProtocolVersion
		}
		return map[string]any{
			"protocolVersion": *protocol,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "voodoo", "version": target.Version},
		}, nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		tools := currentTools()
		if *protocol == "2024-11-05" || *protocol == "2025-03-26" {
			tools = legacyTools()
		}
		return map[string]any{"tools": tools}, nil

	case "tools/call":
		var p struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
			Meta      json.RawMessage `json:"_meta"`
		}
		if err := jsonv2.Unmarshal(req.Params, &p, jsonv2.RejectUnknownMembers(true)); err != nil || p.Name == "" {
			return nil, &rpcError{Code: -32602, Message: "tools/call expects name and an optional arguments object"}
		}
		start := time.Now()
		result, rpcErr := handleToolCall(ctx, p.Name, p.Arguments, drv, resolve)
		if tool, ok := result.(callToolResult); ok {
			status := "ok"
			if tool.IsError {
				status = "error"
			} else if *protocol == "2025-06-18" {
				// MCP structuredContent must be an object. Retain compact text
				// for clients that read only the original content field.
				b := json.RawMessage(tool.Content[0].Text)
				if b[0] == '{' {
					tool.StructuredContent = b
				} else {
					key := "value"
					if b[0] == '[' {
						key = "items"
					}
					tool.StructuredContent, _ = json.Marshal(map[string]json.RawMessage{key: b})
				}
				result = tool
			}
			event := studio.Event{Kind: "mcp", Name: p.Name, Status: status, DurationMS: float64(time.Since(start).Microseconds()) / 1000}
			logctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
			defer cancel()
			if sc, _ := sidecar.Active(logctx); sc != nil && sc.ControlToken != "" {
				_, _ = sidecar.Call(logctx, sc, "mcp.event", event)
			}
		}
		return result, rpcErr

	default:
		return nil, &rpcError{Code: -32601, Message: "method not found. Use initialize, ping, tools/list or tools/call"}
	}
}

func handleToolCall(ctx context.Context, name string, rawArgs json.RawMessage, drv target.Driver, resolve AppResolver) (any, *rpcError) {
	rawArgs = bytes.TrimSpace(rawArgs)
	if len(rawArgs) == 0 {
		rawArgs = json.RawMessage("{}")
	}

	if err := validateArguments(name, rawArgs); err != nil {
		return nil, &rpcError{-32602, err.Error()}
	}
	var out any
	var err error
	switch name {
	case "scan_fields", "verify_score", "set_score", "undo_score", "export_score_recipe", "apply_score_recipe":
		r, invalid := session.NativeToolRequest(name, rawArgs)
		if invalid != nil {
			return nil, &rpcError{-32602, invalid.Error()}
		}
		out, err = session.Do(ctx, "native.tool", r)
	case "scan_apps":
		var a struct {
			RunningOnly bool `json:"running_only"`
		}
		if uErr := json.Unmarshal(rawArgs, &a); uErr != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid scan_apps arguments: " + uErr.Error()}
		}
		var apps []target.App
		apps, err = drv.Scan(ctx)
		if err == nil && a.RunningOnly {
			filtered := make([]target.App, 0, len(apps))
			for _, app := range apps {
				if len(app.Running) > 0 {
					filtered = append(filtered, app)
				}
			}
			apps = filtered
		}
		out = apps

	case "manage_intercepts":
		var a struct {
			App, Action, Name string
			Isolated          bool
		}
		if json.Unmarshal(rawArgs, &a) != nil || strings.TrimSpace(a.App) == "" || (a.Action != "list" && a.Action != "enable" && a.Action != "disable") {
			return nil, &rpcError{Code: -32602, Message: "manage_intercepts requires app and action (list, enable, disable)"}
		}
		var app target.App
		if app, err = resolve(ctx, a.App); err == nil {
			out, err = cdp.ManageIntercepts(ctx, app, a.Isolated, a.Action, a.Name)
		}
	case "attach_app":
		var a struct {
			URL      string `json:"url"`
			Tab      string `json:"tab"`
			App      string `json:"app"`
			Isolated bool   `json:"isolated"`
			Relaunch bool   `json:"relaunch"`
			Port     int    `json:"port"`
		}
		if uErr := json.Unmarshal(rawArgs, &a); uErr != nil || strings.TrimSpace(a.App) == "" {
			return nil, &rpcError{Code: -32602, Message: "attach_app requires app"}
		}
		var app target.App
		if app, err = resolve(ctx, a.App); err == nil {
			out, err = drv.Attach(ctx, app, target.AttachOptions{Tab: a.Tab, URL: a.URL,
				Port:     a.Port,
				Relaunch: a.Relaunch,
				Isolated: a.Isolated,
			})
		}

	case "inspect_runtime":
		var a struct {
			Port       int      `json:"port"`
			Tab        string   `json:"tab"`
			App        string   `json:"app"`
			Probes     []string `json:"probes"`
			Selector   string   `json:"selector"`
			Depth      int      `json:"depth"`
			DurationMs int      `json:"duration_ms"`
			Target     string   `json:"target"`
			Isolated   bool     `json:"isolated"`
		}
		if uErr := json.Unmarshal(rawArgs, &a); uErr != nil || strings.TrimSpace(a.App) == "" {
			return nil, &rpcError{Code: -32602, Message: "inspect_runtime requires app"}
		}
		opts := target.InspectOptions{
			Selector: a.Selector,
			Depth:    a.Depth,
			Target:   a.Target,
			Attach:   target.AttachOptions{Tab: a.Tab, Port: a.Port, Isolated: a.Isolated},
		}
		for _, p := range a.Probes {
			switch strings.ToLower(strings.TrimSpace(p)) {
			case "dom":
				opts.DOM = true
			case "globals":
				opts.Globals = true
			case "modules":
				opts.Modules = true
			case "net":
				opts.Net = true
			case "console":
				opts.Console = true
			default:
				return nil, &rpcError{Code: -32602, Message: fmt.Sprintf("unknown probe %q (expected dom, globals, modules, net, console)", p)}
			}
		}
		if a.DurationMs > 0 {
			durMs := a.DurationMs
			if durMs > maxInspectDurMs {
				durMs = maxInspectDurMs
			}
			opts.Duration = time.Duration(durMs) * time.Millisecond
		}
		var app target.App
		if app, err = resolve(ctx, a.App); err == nil {
			out, err = drv.Inspect(ctx, app, opts)
		}

	case "eval_in_app":
		var a struct {
			Port       int    `json:"port"`
			Tab        string `json:"tab"`
			App        string `json:"app"`
			Expression string `json:"expression"`
			Target     string `json:"target"`
			Isolated   bool   `json:"isolated"`
		}
		if uErr := json.Unmarshal(rawArgs, &a); uErr != nil || strings.TrimSpace(a.App) == "" || strings.TrimSpace(a.Expression) == "" {
			return nil, &rpcError{Code: -32602, Message: "eval_in_app requires app and expression"}
		}
		var app target.App
		if app, err = resolve(ctx, a.App); err == nil {
			out, err = drv.Eval(ctx, app, target.EvalOptions{
				Expression: a.Expression,
				Target:     a.Target,
				Attach:     target.AttachOptions{Tab: a.Tab, Port: a.Port, Isolated: a.Isolated},
			})
		}

	case "apply_mod":
		var a struct {
			Port       int    `json:"port"`
			URL        string `json:"url"`
			Tab        string `json:"tab"`
			App        string `json:"app"`
			ModPath    string `json:"mod_path"`
			Code       string `json:"code"`
			ScriptPath string `json:"script_path"`
			Name       string `json:"name"`
			Isolated   bool   `json:"isolated"`
			Relaunch   bool   `json:"relaunch"`
			Lock       bool
			Sidecar    bool `json:"sidecar"`
		}
		if uErr := json.Unmarshal(rawArgs, &a); uErr != nil {
			return nil, &rpcError{Code: -32602, Message: "invalid apply_mod arguments"}
		}
		if (a.ModPath != "" && (a.Code != "" || a.ScriptPath != "")) || (a.Code != "" && a.ScriptPath != "") {
			return nil, &rpcError{-32602, "apply_mod requires exactly one of mod_path, code, or script_path"}
		}
		if strings.TrimSpace(a.App) == "local" {
			if a.ModPath == "" || a.Tab != "" || a.URL != "" || a.Port != 0 || a.Isolated || a.Relaunch || a.Sidecar || a.Name != "" {
				return nil, &rpcError{-32602, "local apply_mod requires a driver mod_path and optional lock"}
			}
			var r session.Request
			r, err = session.LocalDriverRequest(ctx, a.ModPath, a.Lock)
			if err == nil {
				out, err = session.Do(ctx, "driver.apply", r)
			}
			break
		}
		if modPath := strings.TrimSpace(a.ModPath); modPath != "" {
			out, err = modpkg.Apply(ctx, drv, resolve, modpkg.ApplyOptions{
				Source:       modPath,
				Lock:         a.Lock,
				AppQuery:     strings.TrimSpace(a.App),
				ForceSidecar: a.Sidecar,
				Attach: target.AttachOptions{Tab: a.Tab, URL: a.URL, Port: a.Port,
					Isolated: a.Isolated,
					Relaunch: a.Relaunch,
				},
			})
			break
		}
		if a.Lock {
			return nil, &rpcError{Code: -32602, Message: "lock requires a packaged mod_path"}
		}
		if strings.TrimSpace(a.App) == "" {
			return nil, &rpcError{Code: -32602, Message: "apply_mod requires app (or mod_path with explicit targets)"}
		}
		if strings.TrimSpace(a.ScriptPath) == "" && strings.TrimSpace(a.Code) == "" {
			return nil, &rpcError{Code: -32602, Message: "apply_mod requires mod_path, code, or script_path"}
		}
		var app target.App
		if app, err = resolve(ctx, a.App); err == nil {
			scriptPath := strings.TrimSpace(a.ScriptPath)
			if scriptPath == "" {
				scriptPath, err = stageModFile(app.ID, a.Isolated, a.Name, a.Code)
			}
			if err == nil {
				out, err = drv.Inject(ctx, app, target.InjectOptions{
					ScriptPath: scriptPath,
					Mode:       target.ModeCDP,
					Sidecar:    a.Sidecar,
					Attach: target.AttachOptions{Tab: a.Tab, URL: a.URL, Port: a.Port,
						Isolated: a.Isolated,
						Relaunch: a.Relaunch,
					},
				})
			}
		}

	case "heal_mod":
		var a struct {
			Port          int    `json:"port"`
			Tab           string `json:"tab"`
			Mod           string `json:"mod"`
			App           string `json:"app"`
			Isolated      bool   `json:"isolated"`
			Deep          bool
			IncludePrompt *bool `json:"include_prompt"`
		}
		if uErr := json.Unmarshal(rawArgs, &a); uErr != nil || strings.TrimSpace(a.Mod) == "" {
			return nil, &rpcError{Code: -32602, Message: "heal_mod requires mod"}
		}
		incPrompt := true
		if a.IncludePrompt != nil {
			incPrompt = *a.IncludePrompt
		}
		out, err = modpkg.Heal(ctx, drv, resolve, modpkg.HealOptions{
			Source:        strings.TrimSpace(a.Mod),
			AppQuery:      strings.TrimSpace(a.App),
			IncludePrompt: incPrompt,
			Deep:          a.Deep,
			Attach:        target.AttachOptions{Tab: a.Tab, Port: a.Port, Isolated: a.Isolated},
		})

	case "rollback_mod":
		var a struct {
			ModID    string `json:"mod_id"`
			App      string `json:"app"`
			Isolated bool   `json:"isolated"`
			Relaunch bool   `json:"relaunch"`
		}
		if uErr := json.Unmarshal(rawArgs, &a); uErr != nil || strings.TrimSpace(a.App) == "" {
			return nil, &rpcError{Code: -32602, Message: "rollback_mod requires app"}
		}
		if strings.TrimSpace(a.App) == "local" || session.IsUndoHandle(a.ModID) {
			if strings.TrimSpace(a.App) != "local" || !session.IsUndoHandle(a.ModID) || a.Isolated || a.Relaunch {
				return nil, &rpcError{-32602, "local rollback_mod requires app local and a driver undo handle in mod_id"}
			}
			out, err = session.Do(ctx, "undo.handle", session.Request{Target: "local", Name: a.ModID})
			break
		}
		var app target.App
		if app, err = resolve(ctx, a.App); err == nil {
			if a.ModID != "" {
				out, err = session.Do(ctx, "undo.mod", session.Request{Target: session.TargetKey(app.ID, a.Isolated), Name: a.ModID})
				break
			}
			out, err = drv.Undo(ctx, app, target.UndoOptions{
				Isolated: a.Isolated,
				Relaunch: a.Relaunch,
			})
		}

	default:
		var invalid string
		out, err, invalid = runtimeTool(ctx, name, rawArgs)
		if invalid != "" {
			return nil, &rpcError{Code: -32602, Message: invalid}
		}
	}

	// Do not return debugger endpoints or credentials embedded in page data.
	if err == nil {
		switch name {
		case "attach_app", "inspect_runtime", "eval_in_app", "apply_mod", "heal_mod", "query_graph", "diff_state", "manage_watch":
			var clean []byte
			clean, err = redactedResult(out)
			out = json.RawMessage(clean)
		}
	}
	var b []byte
	if err == nil {
		b, err = json.Marshal(out)
	}
	if err != nil {
		message := sandbox.Redact(err.Error())
		if len(message) > 1024 || message == "[redacted]" {
			message = "details omitted. Check the target and run doctor_report"
		}
		return callToolResult{Content: []textContent{{Type: "text", Text: name + ": " + message}}, IsError: true}, nil
	}
	if len(b) > maxToolTextBytes {
		// Keep a short preview inside a valid document, including at a
		// multibyte boundary. Never return a partial JSON value as the result.
		b, _ = json.Marshal(map[string]any{
			"truncated": true, "bytes": len(b), "preview": strings.ToValidUTF8(string(b[:2048]), ""),
			"hint": "Narrow the request or export the full result with the CLI.",
		})
	}
	return callToolResult{Content: []textContent{{Type: "text", Text: string(b)}}}, nil
}

func stageModFile(appID string, isolated bool, name, code string) (string, error) {
	file := sanitizeModName(name)
	if file == "" {
		if isolated {
			appID += "-isolated"
		}
		file = appID + ".mcp.js"
	}
	if !filepath.IsLocal(file) || filepath.Base(file) != file {
		return "", errors.New("invalid inline mod name")
	}
	dir := filepath.Join(target.DataDir(), "mods")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	st, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", errors.New("inline mod directory must not be a link")
	}
	dst := filepath.Join(dir, file)
	return dst, target.AtomicWriteFile(dst, []byte(code), 0o600)
}

func sanitizeModName(name string) string {
	base := filepath.Base(strings.TrimSpace(name))
	if base == "" || base == "." || base == string(filepath.Separator) {
		return ""
	}
	var b strings.Builder
	for i := 0; i < len(base); i++ {
		c := base[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.' {
			b.WriteByte(c)
		} else {
			b.WriteByte('-')
		}
	}
	clean := strings.Trim(b.String(), ".-")
	if clean == "" {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(clean), ".js") {
		clean += ".js"
	}
	return clean
}

func toolSchemas() []toolDef {
	tools := []toolDef{
		{
			Name:        "scan_apps",
			Description: "Discover Electron, installed Chromium browsers, and live CEF/WebView2 CDP endpoints.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"running_only": map[string]any{"type": "boolean", "description": "Return only currently running apps."},
				},
			},
		},
		{
			Name:        "attach_app",
			Description: "Attach to or reuse a loopback CDP session for a target app.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"app"},
				"properties": map[string]any{
					"tab":      map[string]any{"type": "string", "description": "Single tab ID or unique URL/title substring."},
					"url":      map[string]any{"type": "string", "description": "Navigate a Chromium tab to HTTP(S) after hooks are ready."},
					"app":      map[string]any{"type": "string", "description": "App ID, name, or executable path."},
					"isolated": map[string]any{"type": "boolean", "description": "Use an isolated side-by-side user data profile."},
					"relaunch": map[string]any{"type": "boolean", "description": "Close existing non-CDP instance and relaunch with CDP enabled."},
					"port":     map[string]any{"type": "integer", "description": "Optional explicit loopback CDP port."},
				},
			},
		},
		{
			Name:        "inspect_runtime",
			Description: "Inspect live DOM structure, window globals, preload bridges, bundler/framework internals, network/WebSocket traffic, or console output.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"app"},
				"properties": map[string]any{
					"tab":         map[string]any{"type": "string", "description": "Single tab ID or unique URL/title substring."},
					"port":        map[string]any{"type": "integer", "description": "Explicit loopback CDP port for a live embedded endpoint."},
					"app":         map[string]any{"type": "string", "description": "App ID, name, or executable path."},
					"probes":      map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"dom", "globals", "modules", "net", "console"}}, "description": "Probes to run (default: dom, globals, modules)."},
					"selector":    map[string]any{"type": "string", "description": "CSS selector root for DOM probe (default: body)."},
					"depth":       map[string]any{"type": "integer", "description": "Max DOM depth (1-10, default 4)."},
					"duration_ms": map[string]any{"type": "integer", "description": "Capture duration in milliseconds for net/console probes (max 30000)."},
					"target":      map[string]any{"type": "string", "description": "Optional substring matching target ID, title, or URL."},
					"isolated":    map[string]any{"type": "boolean", "description": "Target isolated session explicitly."},
				},
			},
		},
		{
			Name:        "eval_in_app",
			Description: "Evaluate a JS expression or async function body inside a live app page and return bounded JSON.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"app", "expression"},
				"properties": map[string]any{
					"tab":        map[string]any{"type": "string", "description": "Single tab ID or unique URL/title substring."},
					"port":       map[string]any{"type": "integer", "description": "Explicit loopback CDP port for a live embedded endpoint."},
					"app":        map[string]any{"type": "string", "description": "App ID, name, or executable path."},
					"expression": map[string]any{"type": "string", "description": "JavaScript expression or async body to evaluate."},
					"target":     map[string]any{"type": "string", "description": "Optional substring matching target ID, title, or URL."},
					"isolated":   map[string]any{"type": "boolean", "description": "Target isolated session explicitly."},
				},
			},
		},
		{
			Name:        "apply_mod",
			Description: "Inject or live-update a packaged mod (mod_path) or reversible JS script into a running app with automatic teardown and reload persistence.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"tab":         map[string]any{"type": "string", "description": "Single tab ID or unique URL/title substring."},
					"url":         map[string]any{"type": "string", "description": "Navigate a Chromium tab to HTTP(S) after hooks are ready."},
					"port":        map[string]any{"type": "integer", "description": "Explicit loopback CDP port for a live embedded endpoint."},
					"app":         map[string]any{"type": "string", "description": "App ID, name, or executable path (optional when mod_path declares targets)."},
					"lock":        map[string]any{"type": "boolean", "description": "Verify the packaged voodoo.lock before apply."},
					"mod_path":    map[string]any{"type": "string", "description": "Path to a packaged mod directory, mod.toml, https:// URL, or cached mod ID."},
					"code":        map[string]any{"type": "string", "description": "Inline JS mod code (has access to voodoo.style/mount/listen/patch/onCleanup)."},
					"script_path": map[string]any{"type": "string", "description": "Path to a local JS mod file (used when mod_path and code are omitted)."},
					"name":        map[string]any{"type": "string", "description": "Optional mod filename when staging inline code."},
					"isolated":    map[string]any{"type": "boolean", "description": "Target isolated session explicitly."},
					"relaunch":    map[string]any{"type": "boolean", "description": "Relaunch running non-CDP instance with CDP if needed."},
					"sidecar":     map[string]any{"type": "boolean", "description": "Auto-start and attach the loopback sidecar superpower engine (room, bus, state, relay)."},
				},
			},
		},
		{
			Name:        "heal_mod",
			Description: "Diagnose mod.toml runtime anchors (selectors, globals, bridges) and runtime exceptions against a live app, returning candidate replacements and an agent-ready repair prompt.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"mod"},
				"properties": map[string]any{
					"tab":            map[string]any{"type": "string", "description": "Single tab ID or unique URL/title substring."},
					"port":           map[string]any{"type": "integer", "description": "Explicit loopback CDP port for a live embedded endpoint."},
					"mod":            map[string]any{"type": "string", "description": "Mod directory, mod.toml path, https:// URL, or active mod ID."},
					"app":            map[string]any{"type": "string", "description": "Optional target app ID, name, or executable path."},
					"isolated":       map[string]any{"type": "boolean", "description": "Target isolated session explicitly."},
					"deep":           map[string]any{"type": "boolean", "description": "Match structural anchors against the session baseline."},
					"include_prompt": map[string]any{"type": "boolean", "description": "Include repair prompt even when healthy (default true)."},
				},
			},
		},
		{
			Name:        "rollback_mod",
			Description: "Cleanly undo active live mods (or restore ASAR backup) on a target app without restarting when live.",
			InputSchema: map[string]any{
				"type":     "object",
				"required": []string{"app"},
				"properties": map[string]any{
					"app":      map[string]any{"type": "string", "description": "App ID, name, or executable path."},
					"isolated": map[string]any{"type": "boolean", "description": "Target isolated session explicitly."},
					"mod_id":   map[string]any{"type": "string", "description": "Remove just this packaged mod."},
					"relaunch": map[string]any{"type": "boolean", "description": "Close running instance if needed to restore ASAR."},
				},
			},
		},
		{
			Name:        "manage_intercepts",
			Description: "List, enable or disable scoped Fetch rules in a running mod. Omit name for all rules.",
			InputSchema: map[string]any{"type": "object", "required": []string{"app", "action"}, "properties": map[string]any{
				"app": map[string]any{"type": "string"}, "isolated": map[string]any{"type": "boolean"}, "name": map[string]any{"type": "string"},
				"action": map[string]any{"type": "string", "enum": []string{"list", "enable", "disable"}},
			}},
		},
	}
	return append(tools, runtimeSchemas()...)
}
