package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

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

func TestServePipeRoundTrip(t *testing.T) {
	t.Setenv("LOCALAPPDATA", t.TempDir())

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
	if info := initRes["serverInfo"].(map[string]any); info["version"] != "0.3.0" {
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
	if len(tools) != 18 {
		t.Fatalf("expected 18 tools, got %d", len(tools))
	}

	for i, want := range []string{"scan_apps", "attach_app", "inspect_runtime", "eval_in_app", "apply_mod", "heal_mod", "rollback_mod", "manage_intercepts", "query_graph", "inspect_vdp", "diff_state", "manage_branches", "inspect_wire", "inspect_wasm", "manage_expose", "compile_wish", "studio_status", "doctor_report"} {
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
