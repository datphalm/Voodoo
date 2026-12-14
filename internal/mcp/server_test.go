package mcp

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voodoo/internal/modpkg"
	"voodoo/internal/session"
	"voodoo/internal/target"
)

type stubDriver struct {
	apps       []target.App
	inspectErr error
	lastInject target.InjectOptions
	lastUndo   target.UndoOptions
}

func (s *stubDriver) Name() string { return "stub" }
func (s *stubDriver) Scan(context.Context) ([]target.App, error) {
	return s.apps, nil
}
func (s *stubDriver) Attach(_ context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, error) {
	return &target.AttachResult{AppID: app.ID, Port: 9222, Isolated: opts.Isolated}, nil
}
func (s *stubDriver) Inject(_ context.Context, app target.App, opts target.InjectOptions) (*target.InjectResult, error) {
	s.lastInject = opts
	return &target.InjectResult{AppID: app.ID, Mode: opts.Mode, ScriptPath: opts.ScriptPath}, nil
}
func (s *stubDriver) Watch(context.Context, target.App, target.InjectOptions) error {
	return nil
}
func (s *stubDriver) Undo(_ context.Context, app target.App, opts target.UndoOptions) (*target.UndoResult, error) {
	s.lastUndo = opts
	return &target.UndoResult{AppID: app.ID, CDPRestoredPages: 1, Isolated: opts.Isolated}, nil
}
func (s *stubDriver) Inspect(_ context.Context, app target.App, opts target.InspectOptions) (*target.InspectResult, error) {
	if s.inspectErr != nil {
		return nil, s.inspectErr
	}
	return &target.InspectResult{
		AppID:   app.ID,
		Port:    9222,
		DOM:     &target.DOMSummary{Selector: opts.Selector, Matched: true, EmittedNodes: 3},
		Console: &target.ConsoleSummary{},
	}, nil
}
func (s *stubDriver) Eval(_ context.Context, app target.App, opts target.EvalOptions) (*target.EvalResult, error) {
	if strings.Contains(opts.Expression, "const anchors =") {
		return &target.EvalResult{AppID: app.ID, Port: 9222, Type: "array", Value: json.RawMessage(`[{"kind":"selector","target":"#app-mount","ok":true,"detail":"matched 1"}]`)}, nil
	}
	return &target.EvalResult{AppID: app.ID, Port: 9222, Type: "string", Value: json.RawMessage(`"ok:"` + `""`)}, nil
}

func isolateStateDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, dir)
	}
}

func TestServePipeRoundTrip(t *testing.T) {
	isolateStateDir(t)

	drv := &stubDriver{
		apps: []target.App{
			{ID: "discord", Name: "Discord", Running: []target.ProcInfo{{PID: 100, IsMain: true}}},
			{ID: "obsidian", Name: "Obsidian"},
		},
	}
	resolve := func(_ context.Context, q string) (target.App, error) {
		for _, a := range drv.apps {
			if a.ID == q {
				return a, nil
			}
		}
		return target.App{}, errors.New("not found")
	}

	inR, inW := io.Pipe()
	outR, outW := io.Pipe()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	errCh := make(chan error, 1)
	go func() {
		err := Serve(ctx, inR, outW, drv, resolve)
		_ = outW.Close()
		errCh <- err
	}()

	scanOut := bufio.NewScanner(outR)
	scanOut.Buffer(make([]byte, 64*1024), 1024*1024)

	sendReq := func(line string) map[string]any {
		t.Helper()
		if _, err := io.WriteString(inW, line+"\n"); err != nil {
			t.Fatalf("write request: %v", err)
		}
		if !scanOut.Scan() {
			t.Fatalf("missing response for %s (err=%v)", line, scanOut.Err())
		}
		var m map[string]any
		if err := json.Unmarshal(scanOut.Bytes(), &m); err != nil {
			t.Fatalf("invalid response JSON %q: %v", scanOut.Text(), err)
		}
		return m
	}

	// Numeric ID initialize
	initResp := sendReq(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`)
	if initResp["id"] != float64(1) {
		t.Fatalf("numeric ID did not round-trip: %#v", initResp["id"])
	}
	initRes := initResp["result"].(map[string]any)
	if info := initRes["serverInfo"].(map[string]any); info["version"] != "1.0.0" {
		t.Fatalf("unexpected server version: %v", info)
	}
	if initRes["protocolVersion"] != "2025-03-26" {
		t.Fatalf("protocolVersion = %v", initRes["protocolVersion"])
	}

	// Notification produces no reply
	_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","method":"notifications/initialized"}`+"\n")

	// String ID tools/list
	listResp := sendReq(`{"jsonrpc":"2.0","id":"list-1","method":"tools/list"}`)
	if listResp["id"] != "list-1" {
		t.Fatalf("string ID did not round-trip: %#v", listResp["id"])
	}
	tools := listResp["result"].(map[string]any)["tools"].([]any)
	if len(tools) != 30 {
		t.Fatalf("expected 30 tools, got %d", len(tools))
	}

	frozen, err := json.Marshal(tools[:18])
	if err != nil || fmt.Sprintf("%x", sha256.Sum256(frozen)) != "ac58056dba6bff90e2e87f453ce5ea55fb16354ee02b0996725d111393566edb" {
		t.Fatal("v0.3 MCP schema, description or tool ordering changed")
	}
	for i, want := range []string{"scan_apps", "attach_app", "inspect_runtime", "eval_in_app", "apply_mod", "heal_mod", "rollback_mod", "manage_intercepts", "query_graph", "inspect_vdp", "diff_state", "manage_branches", "inspect_wire", "inspect_wasm", "manage_expose", "compile_wish", "studio_status", "doctor_report", "capture_trace", "inspect_shaders", "uia_action", "manage_watch", "manage_packages", "compile_blueprint", "scan_fields", "verify_score", "set_score", "undo_score", "export_score_recipe", "apply_score_recipe"} {
		if got := tools[i].(map[string]any)["name"]; got != want {
			t.Fatalf("tool %d = %v, want %s", i+1, got, want)
		}
	}
	bad := sendReq(`{"jsonrpc":"2.0","id":"bad-action","method":"tools/call","params":{"name":"manage_intercepts","arguments":{"app":"discord","action":"anything"}}}`)
	if bad["error"] == nil {
		t.Fatal("invalid action accepted")
	}
	// scan_apps running_only
	scanResp := sendReq(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"scan_apps","arguments":{"running_only":true}}}`)
	scanText := scanResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(scanText, `"discord"`) || strings.Contains(scanText, `"obsidian"`) {
		t.Fatalf("running_only filter failed: %s", scanText)
	}

	// Large (>70KB) inline apply_mod verifies 4MB scanner + atomic staging
	bigCode := "// " + strings.Repeat("x", 70*1024) + "\nvoodoo.style('body{}');"
	applyMsg, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "apply-big",
		"method":  "tools/call",
		"params": map[string]any{
			"name": "apply_mod",
			"arguments": map[string]any{
				"app":      "discord",
				"code":     bigCode,
				"name":     "../evil/banner",
				"isolated": true,
				"sidecar":  true,
			},
		},
	})
	applyResp := sendReq(string(applyMsg))
	if applyResp["id"] != "apply-big" {
		t.Fatalf("id mismatch: %v", applyResp["id"])
	}
	if !drv.lastInject.Sidecar {
		t.Fatalf("expected Sidecar=true forwarded to drv.Inject")
	}
	stagedBytes, err := os.ReadFile(drv.lastInject.ScriptPath)
	if err != nil || !bytes.Contains(stagedBytes, []byte("voodoo.style")) {
		t.Fatalf("staged file read failed (%s): %v", drv.lastInject.ScriptPath, err)
	}
	if !strings.HasSuffix(drv.lastInject.ScriptPath, "banner.js") {
		t.Fatalf("expected sanitized banner.js path, got %s", drv.lastInject.ScriptPath)
	}

	// inspect_runtime failure returns isError: true rather than breaking framing
	drv.inspectErr = errors.New("target not attached")
	errResp := sendReq(`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"inspect_runtime","arguments":{"app":"discord"}}}`)
	if errResp["result"].(map[string]any)["isError"] != true {
		t.Fatalf("expected isError=true, got %#v", errResp)
	}

	// rollback_mod
	undoResp := sendReq(`{"jsonrpc":"2.0","id":"undo-1","method":"tools/call","params":{"name":"rollback_mod","arguments":{"app":"discord","isolated":true}}}`)
	if undoResp["id"] != "undo-1" || !drv.lastUndo.Isolated {
		t.Fatalf("rollback_mod failed: %#v", undoResp)
	}

	// apply_mod via mod_path + heal_mod (7th tool)
	pkgDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(pkgDir, "mod.toml"), []byte("[mod]\nid = \"mcp-pkg\"\ntargets = [\"discord\"]\n[anchors]\nselectors = [\"#app-mount\"]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(pkgDir, "mod.js"), []byte("voodoo.style('body{}');"), 0o644)

	pkgReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "apply-pkg",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "apply_mod",
			"arguments": map[string]any{"mod_path": pkgDir, "isolated": true},
		},
	})
	pkgResp := sendReq(string(pkgReq))
	if pkgResp["result"].(map[string]any)["isError"] == true {
		t.Fatalf("apply_mod with mod_path failed: %#v", pkgResp)
	}

	drv.inspectErr = nil
	healReq, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      "heal-1",
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "heal_mod",
			"arguments": map[string]any{"mod": "mcp-pkg"},
		},
	})
	healResp := sendReq(string(healReq))
	healTxt := healResp["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(healTxt, `"status":"healthy"`) {
		t.Fatalf("expected healthy heal_mod output, got: %s", healTxt)
	}

	_ = inW.Close()
	if err := <-errCh; err != nil {
		t.Fatalf("Serve returned error: %v", err)
	}
}

func TestProtocolErrorsAndBoundaries(t *testing.T) {
	isolateStateDir(t)
	ctx := t.Context()
	drv := &stubDriver{}
	resolve := func(context.Context, string) (target.App, error) { return target.App{ID: "test"}, nil }
	if err := Serve(ctx, nil, nil, nil, nil); err == nil {
		t.Fatal("accepted missing driver")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := Serve(canceled, strings.NewReader("{}"), io.Discard, drv, resolve); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	input := strings.NewReader("\n{\n" + `{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n" + `{"id":3,"method":"bad"}` + "\n" + `{"id":4,"method":"tools/call","params":{}}`)
	var out bytes.Buffer
	if err := Serve(ctx, input, &out, drv, resolve); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	for _, code := range []int{-32700, 0, -32601, -32602} {
		var res rpcResponse
		if err := dec.Decode(&res); err != nil || (code == 0) != (res.Error == nil) || res.Error != nil && res.Error.Code != code {
			t.Fatal(code, res.Error, err)
		}
	}
	for _, raw := range []string{"{", `{"id":2,"method":"ping"}`} {
		r, w := io.Pipe()
		r.Close()
		if err := Serve(ctx, strings.NewReader(raw), w, drv, resolve); !errors.Is(err, io.ErrClosedPipe) {
			t.Fatal(err)
		}
		w.Close()
	}
	for _, tc := range [][2]string{
		{"scan_apps", "[]"}, {"attach_app", ""}, {"inspect_runtime", "{}"}, {"inspect_runtime", `{"app":"test","probes":["invalid"]}`},
		{"eval_in_app", "{}"}, {"apply_mod", "[]"}, {"apply_mod", `{"lock":true}`}, {"apply_mod", "{}"}, {"apply_mod", `{"app":"a"}`},
		{"heal_mod", "{}"}, {"rollback_mod", "{}"}, {"not_a_tool", "{}"}, {"inspect_wire", "null"}, {"query_graph", `{"private":1}`},
		{"manage_watch", `{"action":"kill"}`}, {"diff_state", "{}"}, {"uia_action", `{"pid":42,"action":"set-value"}`},
		{"manage_packages", `{"action":"pull","source":""}`}, {"manage_branches", `{"action":null}`},
	} {
		if _, e := handleToolCall(ctx, tc[0], []byte(tc[1]), drv, resolve); e == nil || e.Code != -32602 {
			t.Errorf("%v: %v", tc, e)
		}
	}
	if _, e := handleToolCall(ctx, "inspect_runtime", []byte(`{"app":"test","duration_ms":999999,"probes":["dom","globals","modules","net","console"]}`), drv, resolve); e != nil {
		t.Fatal(e)
	}
	for name, want := range map[string]string{"": "app-isolated.mcp.js", "...": "app-isolated.mcp.js", "../X Y.js": "X-Y.js"} {
		file, err := stageModFile("app", true, name, "const a=1")
		if err != nil || file != filepath.Join(target.DataDir(), "mods", want) {
			t.Fatal(file, err)
		}
	}
}

func TestRuntimeToolsWithoutSidecar(t *testing.T) {
	isolateStateDir(t)
	ctx := t.Context()
	for _, tc := range []struct {
		name, args string
		failed     bool
	}{
		{"inspect_wire", `{"format":"protobuf","base64":"CAI="}`, false},
		{"inspect_wasm", `{"base64":"AGFzbQEAAAA="}`, false},
		{"doctor_report", "{}", false}, {"studio_status", "{}", false}, {"manage_expose", `{"action":"status"}`, false},
		{"inspect_vdp", "{}", false}, {"manage_watch", `{"action":"status"}`, false},
		{"manage_branches", `{"action":"list","app":"unattached"}`, true},
		{"compile_wish", `{"spec":{},"app":"unattached"}`, true},
		{"query_graph", `{"app":"unattached"}`, true},
		{"diff_state", `{"action":"compare"}`, true}, {"capture_trace", `{"action":"stop"}`, true},
		{"inspect_shaders", `{"app":"unattached"}`, true},
		{"uia_action", `{"node":"uia/edit","pid":41,"action":"toggle","app":"unattached"}`, true},
		{"compile_blueprint", `{"spec":{"id":"signal","target":"chrome","nodes":[{"id":"a","kind":"trigger","op":"bus","value":"begin"},{"id":"b","kind":"action","op":"bus.publish","args":{"topic":"done"}}],"edges":[{"from":"a","to":"b"}]}}`, false},
	} {
		out, err, invalid := runtimeTool(ctx, tc.name, []byte(tc.args))
		if invalid != "" || (err != nil) != tc.failed {
			t.Errorf("%s: %s %v", tc.name, invalid, err)
		}
		if tc.name == "compile_blueprint" && err == nil {
			if _, err := modpkg.ParseManifest([]byte(out.(map[string]string)["manifest"])); err != nil {
				t.Fatal(err)
			}
		}
	}
	root := t.TempDir()
	pkg, archive, install := filepath.Join(root, "source"), filepath.Join(root, "pkg.tar.gz"), filepath.Join(root, "installed")
	for _, tc := range [][3]string{{"init", pkg, ""}, {"pack", pkg, archive}, {"verify", archive, ""}, {"pull", archive, install}, {"verify", install, ""}} {
		args, _ := json.Marshal(map[string]string{"action": tc[0], "source": tc[1], "dest": tc[2], "name": "note"})
		if _, err, invalid := runtimeTool(ctx, "manage_packages", args); err != nil || invalid != "" {
			t.Fatal(tc[0], err, invalid)
		}
	}
	if report, err := session.Recover(ctx); err != nil || len(report.Recovered) != 1 {
		t.Fatal(report, err)
	}
	if _, err := os.Stat(install); !os.IsNotExist(err) {
		t.Fatal("pulled package survived recovery")
	}
}
