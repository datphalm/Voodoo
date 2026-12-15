package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"voodoo/internal/pkgmgr"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

type contractDriver struct{ *stubDriver }

func (d contractDriver) Attach(_ context.Context, app target.App, _ target.AttachOptions) (*target.AttachResult, error) {
	return &target.AttachResult{AppID: app.ID, Port: 9222, BrowserWSURL: "ws://127.0.0.1/devtools/browser/fixture-do-not-disclose", Targets: []target.CDPTarget{{WebSocketDebuggerURL: "ws://127.0.0.1/devtools/page/fixture-do-not-disclose"}}}, nil
}

func (d contractDriver) Eval(_ context.Context, app target.App, _ target.EvalOptions) (*target.EvalResult, error) {
	return &target.EvalResult{AppID: app.ID, Value: json.RawMessage(`{"answer":42,"authorization":"fixture-do-not-disclose"}`)}, nil
}

func fixtureApp(context.Context, string) (target.App, error) { return target.App{ID: "fixture"}, nil }

// Keep the real loopback transport, session operations and package checks.
// Stub page, native and gateway operations to keep their effects local.
func contractSession(t *testing.T) {
	t.Helper()
	sc, err := sidecar.StartServer(sidecar.Config{Control: func(s *sidecar.Server) sidecar.Control {
		c := session.New(s)
		run := c.Run
		c.Run = func(ctx context.Context, op string, raw json.RawMessage) (any, error) {
			var r session.Request
			if err := json.Unmarshal(raw, &r); err != nil {
				return nil, err
			}
			switch op {
			case "intercepts":
				if r.Action == "list" && r.Target == "fixture" {
					return []any{}, nil
				}
			case "shader.inspect":
				if r.Target == "fixture" && r.Tab == "demo" {
					return map[string]int{"draws": 3}, nil
				}
			case "uia.set-value":
				if r.PID == 42 && r.Node == "uia/box" && string(r.Value) == `"demo"` {
					return true, nil
				}
			case "expose.start":
				return map[string]string{"url": "http://127.0.0.1:1234", "token": "fixture-do-not-disclose"}, nil
			default:
				if strings.HasPrefix(op, "uia.") {
					return nil, errors.New("unexpected native operation")
				}
				return run(ctx, op, raw)
			}
			return nil, errors.New("unexpected fixture arguments")
		}
		return c
	}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		// Concurrent loopback calls may pre-dial a spare connection. Close
		// it before Shutdown so a never-used connection cannot block drain.
		http.DefaultClient.CloseIdleConnections()
		if err := sc.Close(); err != nil {
			t.Error(err)
		}
	})
	info := sc.Info()
	raw, err := json.Marshal(info)
	if err != nil {
		t.Fatal(err)
	}
	if err := target.AtomicWriteFile(filepath.Join(target.DataDir(), "sidecar.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := target.SaveSession(target.Session{AppID: "fixture", Managed: true, KeeperAddr: info.Addr, KeeperToken: info.ControlToken}); err != nil {
		t.Fatal(err)
	}
	if _, err := session.Do(t.Context(), "trace.start", session.Request{}); err != nil {
		t.Fatal(err)
	}
}

func TestAllToolContracts(t *testing.T) {
	isolateStateDir(t)
	contractSession(t)
	dir := filepath.Join(t.TempDir(), "fixture")
	if _, err := pkgmgr.Init(t.Context(), dir, "fixture"); err != nil {
		t.Fatal(err)
	}
	path, err := json.Marshal(dir)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, valid, invalid string }{
		{"scan_apps", `{"running_only":false}`, `{"running_only":"true"}`},
		{"attach_app", `{"app":"fixture"}`, `{"app":"fixture","port":65536}`},
		{"inspect_runtime", `{"app":"fixture","probes":["dom"],"depth":3}`, `{"app":"fixture","depth":-1}`},
		{"eval_in_app", `{"app":"fixture","expression":"6 * 7"}`, `{"app":"fixture","expression":" "}`},
		{"apply_mod", `{"app":"fixture","code":"void 0"}`, `{"app":"fixture","script_path":"sample.js","code":"void 0"}`},
		{"heal_mod", fmt.Sprintf(`{"mod":%s,"app":"fixture","include_prompt":false}`, path), `{"mod":"fixture","deep":null}`},
		{"rollback_mod", `{"app":"fixture"}`, `{"app":"fixture","mod_id":" "}`},
		{"manage_intercepts", `{"app":"fixture","action":"list"}`, `{"app":"fixture","action":"remove"}`},
		{"query_graph", `{"kind":"cdp"}`, `{"attributes":"none"}`},
		{"inspect_vdp", `{}`, `{"kind":"vdp"}`},
		{"diff_state", `{"action":"capture","name":"first"}`, `{"action":"compare"}`},
		{"manage_branches", `{"action":"list"}`, `{"action":"fork"}`},
		{"inspect_wire", `{"format":"protobuf","base64":"CAI="}`, `{"format":"protobuf","base64":"^"}`},
		{"inspect_wasm", `{"base64":"AGFzbQEAAAA="}`, `{"base64":[0]}`},
		{"manage_expose", `{"action":"start"}`, `{"action":"start","config":{"port":-1}}`},
		{"compile_wish", `{"spec":{"id":"signal","target":"local","action":"bus.publish","topic":"demo.ready","value":1}}`, `{"spec":{"id":"x","target":"local","action":"bus.publish"}}`},
		{"studio_status", `{}`, `{"config":{}}`},
		{"doctor_report", `{}`, `[]`},
		{"capture_trace", `{"action":"snapshot"}`, `{"action":"start","config":{"capacity":8193}}`},
		{"inspect_shaders", `{"app":"fixture","tab":"demo"}`, `{"app":null}`},
		{"uia_action", `{"pid":42,"action":"set-value","node":"uia/box","value":"demo"}`, `{"pid":42,"action":"toggle","node":"x","selector":"button"}`},
		{"manage_watch", `{"action":"status"}`, `{"action":"start","app":"fixture","config":{"mods":[]}}`},
		{"manage_packages", fmt.Sprintf(`{"action":"verify","source":%s}`, path), `{"action":"pull","source":"demo"}`},
		{"compile_blueprint", `{"spec":{"id":"signal","target":"local","nodes":[{"id":"a","kind":"trigger","op":"apply"},{"id":"b","kind":"action","op":"bus.publish","args":{"topic":"done"}}],"edges":[{"from":"a","to":"b"}]}}`, `{"spec":{"nodes":[{}],"edges":[]}}`},
	}
	// No native fixture is connected here. Each valid scanner request must
	// fail closed. The real connected path runs in drivers integration tests.
	scanner := []struct{ name, valid, invalid string }{
		{"scan_fields", `{"mode":"exact","value":100}`, `{"mode":"changed","value":100}`},
		{"verify_score", `{}`, `{"pid":42}`},
		{"set_score", `{"score":-1}`, `{"score":2147483648}`},
		{"undo_score", `{}`, `{"receipt":"1"}`},
		{"export_score_recipe", `{"score":321}`, `{"score":1,"path":"x"}`},
		{"apply_score_recipe", `{"toml":"unavailable"}`, `{"toml":"x","address":"0"}`},
	}
	cases = append(cases, scanner...)
	cfg, err := os.ReadFile("../../mcp.json")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		MCPServers map[string]struct {
			Command     string
			Args, Tools []string
		}
	}
	if err := json.Unmarshal(cfg, &config); err != nil {
		t.Fatal(err)
	}
	server := config.MCPServers["voodoo"]
	if server.Command != "voodoo" || len(server.Args) != 1 || server.Args[0] != "mcp" || len(server.Tools) != len(cases) || len(currentTools()) != len(cases) {
		t.Fatal("MCP configuration differs from the tool catalog")
	}

	// Each connection gets the same malformed/valid pairs. Valid calls must
	// still work after every rejected input, independent of other clients.
	var input strings.Builder
	input.WriteString(`{"jsonrpc":"2.0","id":0,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}` + "\n")
	for i, tc := range cases {
		tool := currentTools()[i]
		if tc.name != tool.Name || server.Tools[i] != tc.name || tool.InputSchema["additionalProperties"] != false {
			t.Fatalf("schema mismatch for %s", tc.name)
		}
		for _, args := range []string{tc.invalid, tc.valid} {
			fmt.Fprintf(&input, `{"id":%q,"jsonrpc":"2.0","method":"tools/call","params":{"name":%q,"arguments":%s}}`+"\n", tc.name, tc.name, args)
		}
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			drv := contractDriver{&stubDriver{apps: []target.App{{ID: "fixture"}}}}
			var buf bytes.Buffer
			if err := Serve(t.Context(), strings.NewReader(input.String()), &buf, drv, fixtureApp); err != nil {
				t.Error(err)
				return
			}
			if strings.Contains(buf.String(), "fixture-do-not-disclose") {
				t.Error("exposed a credential or debugger URL")
				return
			}
			dec := json.NewDecoder(&buf)
			var init rpcResponse
			if err := dec.Decode(&init); err != nil || init.Error != nil {
				t.Error("initialize", err, init.Error)
				return
			}
			for _, tc := range cases {
				var bad rpcResponse
				if err := dec.Decode(&bad); err != nil || bad.Error == nil || bad.Error.Code != -32602 || bad.Error.Message == "" || string(bad.ID) != fmt.Sprintf("%q", tc.name) {
					t.Errorf("%s: malformed call %v, %+v", tc.name, err, bad)
				}
				var ok struct {
					ID     string
					Error  *rpcError
					Result callToolResult
				}
				if err := dec.Decode(&ok); err != nil || ok.ID != tc.name || ok.Error != nil || len(ok.Result.Content) != 1 {
					t.Errorf("%s: malformed response %v, %v", tc.name, err, ok.Error)
					return
				}
				if slices.Contains(scanner, tc) {
					if !ok.Result.IsError || !strings.Contains(ok.Result.Content[0].Text, "no authorized local native fixture") || len(ok.Result.StructuredContent) != 0 {
						t.Errorf("%s: unbound scanner did not fail closed: %+v", tc.name, ok.Result)
					}
					continue
				}
				if ok.Result.IsError || !json.Valid([]byte(ok.Result.Content[0].Text)) || !json.Valid(ok.Result.StructuredContent) || ok.Result.StructuredContent[0] != '{' {
					t.Errorf("%s: valid call %v, %v, %v", tc.name, err, ok.Error, ok.Result.Content)
				}
			}
			if dec.Decode(new(any)) != io.EOF {
				t.Error("unexpected reply")
			}
		})
	}
	wg.Wait()
}

func TestMCPFramingRecovery(t *testing.T) {
	isolateStateDir(t)
	var out bytes.Buffer
	input := strings.Join([]string{
		`{"id":{},"method":"ping"}`,
		`{"jsonrpc":"1.0","id":2,"method":"ping"}`,
		`{"id":1,"method":"tools/call","params":{"name":"scan_apps","arguments":{"running_only":true,"running_only":false}}}`,
		`[]`,
		`{"id":1,`,
		strings.Repeat("x", maxScanTokenBytes+1),
		`{"method":"notifications/initialized"}`,
		`{"id":9007199254740993,"method":"ping"}`,
	}, "\n")
	if err := Serve(t.Context(), strings.NewReader(input), &out, &stubDriver{}, fixtureApp); err != nil {
		t.Fatal(err)
	}
	dec := json.NewDecoder(&out)
	for i, code := range []int{-32600, -32600, -32600, -32600, -32700, -32600, 0} {
		var res rpcResponse
		if err := dec.Decode(&res); err != nil {
			t.Fatal(err)
		}
		if code == 0 {
			if res.Error != nil || string(res.ID) != "9007199254740993" {
				t.Fatal("lost final ID", string(res.ID), res.Error)
			}
		} else if res.Error == nil || res.Error.Code != code || string(res.ID) != "null" {
			t.Fatalf("line %d: %+v", i, res)
		}
	}
}

func TestDriverToolBoundaries(t *testing.T) {
	isolateStateDir(t)
	for _, tc := range []struct{ name, args string }{
		{"apply_mod", `{"app":"local","code":"void 0"}`},
		{"apply_mod", `{"app":"local","mod_path":"mod.toml","port":5}`},
		{"apply_mod", `{"app":"local","mod_path":"mod.toml","relaunch":true}`},
		{"inspect_runtime", `{"app":"fixture","relaunch":true}`},
		{"eval_in_app", `{"app":"fixture","expression":"1","url":"http://127.0.0.1/"}`},
		{"heal_mod", `{"mod":"mod.toml","relaunch":true}`},
		{"rollback_mod", `{"app":"local","mod_id":"native/1"}`},
		{"rollback_mod", `{"app":"wrong","mod_id":"undo_123"}`},
		{"scan_fields", `{"mode":"exact"}`},
		{"scan_fields", `{"mode":"unchanged","value":100}`},
		{"verify_score", `{"address":"0x1234"}`},
		{"set_score", `{"score":-2147483649}`},
		{"apply_score_recipe", `{"toml":"` + strings.Repeat("x", 1025) + `"}`},
	} {
		// Both checks must finish before any application discovery or launch.
		if _, bad := handleToolCall(t.Context(), tc.name, []byte(tc.args), nil, nil); bad == nil || bad.Code != -32602 {
			t.Fatalf("accepted invalid driver call %s, %v", tc.name, bad)
		}
	}
	offline := `{"spec":{"id":"offline","target":"local","action":"vdp.invoke","name":"recipe.apply","driver":"vm","backend":"jvm","args":{"path":"/root/player/score","value":110}}}`
	result, err := handleToolCall(t.Context(), "compile_wish", []byte(offline), nil, nil)
	reply, ok := result.(callToolResult)
	if err != nil || !ok || reply.IsError || len(reply.Content) != 1 || !strings.Contains(reply.Content[0].Text, "[drivers.vm]") {
		t.Fatalf("offline driver wish failed: %v, %v", reply.Content, err)
	}
	if info, _ := sidecar.Active(t.Context()); info != nil {
		t.Fatal("unexpected Sidecar launch")
	}
}

func TestBoundedResultsAndErrors(t *testing.T) {
	isolateStateDir(t)
	drv := &stubDriver{apps: []target.App{{ID: "demo", Name: strings.Repeat("表", maxToolTextBytes)}}}
	out, err := handleToolCall(t.Context(), "scan_apps", nil, drv, fixtureApp)
	if err != nil {
		t.Fatal(err)
	}
	text := out.(callToolResult).Content[0].Text
	if !json.Valid([]byte(text)) || !strings.Contains(text, `"truncated":true`) || len(text) > maxToolTextBytes {
		t.Fatal("unbounded or malformed JSON result")
	}
	drv.inspectErr = errors.New("Authorization: Bearer fixture-do-not-disclose")
	out, err = handleToolCall(t.Context(), "inspect_runtime", []byte(`{"app":"fixture"}`), drv, fixtureApp)
	if err != nil || !out.(callToolResult).IsError || strings.Contains(out.(callToolResult).Content[0].Text, "fixture-do-not-disclose") {
		t.Fatal("error was not redacted")
	}
}

func TestNegotiatedCatalogAndResult(t *testing.T) {
	isolateStateDir(t)
	for _, version := range []string{"2024-11-05", "2025-03-26", "2025-06-18", "future"} {
		requests := fmt.Sprintf(`{"id":1,"method":"initialize","params":{"protocolVersion":%q}}
{"id":2,"method":"tools/list"}
{"id":3,"method":"tools/call","params":{"name":"scan_apps","argument":{}}}
{"id":4,"method":"tools/call","params":{"name":"scan_apps","_meta":{"progressToken":"client"}}}
`, version)
		var out bytes.Buffer
		if err := Serve(t.Context(), strings.NewReader(requests), &out, &stubDriver{apps: []target.App{}}, fixtureApp); err != nil {
			t.Fatal(err)
		}
		dec := json.NewDecoder(&out)
		var init struct {
			Result struct{ ProtocolVersion string }
		}
		var listing struct{ Result struct{ Tools []toolDef } }
		var invalid rpcResponse
		var call struct{ Result callToolResult }
		for _, dst := range []any{&init, &listing, &invalid, &call} {
			if err := dec.Decode(dst); err != nil {
				t.Fatal(err)
			}
		}
		want := version
		if version == "future" {
			want = "2025-06-18"
		}
		if init.Result.ProtocolVersion != want || len(listing.Result.Tools) != 30 || invalid.Error == nil || invalid.Error.Code != -32602 {
			t.Fatalf("negotiation %s: %v, %d tools, %v", version, init, len(listing.Result.Tools), invalid.Error)
		}
		modern := want == "2025-06-18"
		_, strict := listing.Result.Tools[0].InputSchema["additionalProperties"]
		if strict != modern || (string(call.Result.StructuredContent) == `{"items":[]}`) != modern || len(call.Result.Content) != 1 || call.Result.Content[0].Text != "[]" {
			t.Fatalf("wrong catalog or result for %s: %+v", version, call.Result)
		}
	}
}

func TestStagingDirectoryBoundaries(t *testing.T) {
	isolateStateDir(t)
	if _, err := stageModFile("../outside", false, "", "void 0"); err == nil {
		t.Fatal("accepted app ID as a path")
	}
	dest := t.TempDir()
	if err := os.MkdirAll(target.DataDir(), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(dest, filepath.Join(target.DataDir(), "mods")); err != nil {
		t.Skip(err)
	}
	if _, err := stageModFile("demo", false, "note", "void 0"); err == nil {
		t.Fatal("staged through link")
	}
	if contents, err := os.ReadDir(dest); err != nil || len(contents) != 0 {
		t.Fatal("changed linked directory", err)
	}
}
