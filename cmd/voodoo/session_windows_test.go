package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/sidecar"
)

func TestSessionLifecycle(t *testing.T) {
	if testing.Short() {
		t.Skip("builds the CLI and external VDP driver")
	}
	root := t.TempDir()
	exe := filepath.Join(root, "voodoo.exe")
	driver := filepath.Join(root, "driver.exe")
	for path, pkg := range map[string]string{exe: ".", driver: "../../internal/vdp/testdata/driver"} {
		if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", path, pkg).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
	}
	t.Setenv("LOCALAPPDATA", root)
	t.Setenv("APPDATA", root)
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	defer func() {
		cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
		defer stop()
		if _, err := sidecar.Stop(cleanup); err != nil {
			t.Error(err)
		}
	}()
	cli := func(args ...string) string {
		t.Helper()
		out, err := exec.CommandContext(ctx, exe, append(args, "--json")...).CombinedOutput()
		if err != nil || !json.Valid(out) {
			t.Fatalf("%s: %v: %s", args[0], err, out)
		}
		return string(out)
	}
	rpc := func(name, args string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, exe, "mcp")
		cmd.Stdin = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"` + name + `","arguments":` + args + `}}`)
		out, err := cmd.Output()
		var reply struct {
			Result struct {
				Content []struct{ Text string }
				IsError bool
			}
		}
		if err != nil || json.Unmarshal(out, &reply) != nil || reply.Result.IsError || len(reply.Result.Content) != 1 {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
		return reply.Result.Content[0].Text
	}
	const counter = "test-driver/workspace/counter"
	const scope = `{"cells":[{"node":"test-driver/workspace/counter","name":"count"}]}`
	cli("vdp", "connect", "--command", driver)
	info, _ := sidecar.Active(ctx)
	if info == nil || info.ControlToken == "" || info.Token == info.ControlToken {
		t.Fatal("control credentials were not isolated")
	}
	request := func(method, url, token, origin, body string, want int) string {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != want {
			t.Fatalf("%s: %v, HTTP %d", url, err, resp.StatusCode)
		}
		return string(b)
	}
	for _, path := range []string{"/api/control", "/api/stop"} {
		request("POST", info.URL+path, info.Token, "", "{}", 401)
		request("POST", info.URL+path, info.ControlToken, "https://example.invalid", "{}", 401)
	}
	type endpoint struct{ URL, Token string }
	var studio, gateway endpoint
	if json.Unmarshal([]byte(cli("studio", "start")), &studio) != nil || studio.Token == "" {
		t.Fatal("missing Studio session")
	}
	if b := request("GET", studio.URL+"/api/graph?target=local", studio.Token, "", "", 200); !strings.Contains(b, counter) {
		t.Fatalf("Studio graph: %s", b)
	}
	if !strings.Contains(rpc("query_graph", `{"selector":"counter"}`), counter) || !strings.Contains(rpc("inspect_vdp", "{}"), "test-driver") {
		t.Fatal("MCP driver not found")
	}
	if !strings.Contains(rpc("studio_status", "{}"), studio.URL) {
		t.Fatal("missing Studio status")
	}
	rpc("inspect_wire", `{"format":"protobuf","base64":"CCo="}`)
	rpc("inspect_wasm", `{"base64":"AGFzbQEAAAA="}`)
	rpc("diff_state", `{"action":"capture","name":"a","scope":`+scope+`}`)
	cli("branch", "list", "--scope", scope)
	if out, err := exec.CommandContext(ctx, exe, "vdp", "disconnect", "test-driver").CombinedOutput(); err == nil || !bytes.Contains(out, []byte("branch history")) {
		t.Fatalf("disconnect invalidated a live branch: %v: %s", err, out)
	}
	rpc("manage_branches", `{"action":"fork","name":"blue"}`)
	cli("trace", "start")
	request("POST", info.URL+"/api/bus", info.Token, "", `{"topic":"qa.capture","data":1}`, 200)
	cli("graph", "invoke", counter, "increment")
	var snapshot struct{ Mermaid string }
	if err := json.Unmarshal([]byte(cli("trace", "snapshot", "--format", "mermaid")), &snapshot); err != nil || !strings.Contains(snapshot.Mermaid, "graph.invoke") {
		t.Fatal("missing CLI mutation in trace snapshot", err, snapshot.Mermaid)
	}
	diagram := filepath.Join(root, "trace.mmd")
	var output struct{ File string }
	if err := json.Unmarshal([]byte(cli("trace", "stop", "--format", "mermaid", "--out", diagram)), &output); err != nil || output.File != diagram {
		t.Fatal("wrong trace output path", err, output.File)
	}
	if data, err := os.ReadFile(diagram); err != nil || !bytes.HasPrefix(data, []byte("flowchart LR\n")) || !bytes.Contains(data, []byte("graph.invoke")) {
		t.Fatalf("invalid trace file: %v, %q", err, data)
	}
	cli("diff", "capture", "b", "--scope", scope)
	changes := rpc("diff_state", `{"action":"compare","from":"a","to":"b"}`)
	if !strings.Contains(changes, "vdp") || !strings.Contains(changes, "qa.capture") {
		t.Fatal("missing VDP or bus diff")
	}
	cli("diff", "drop", "b")
	if err := exec.CommandContext(ctx, exe, "diff", "compare", "a", "b").Run(); err == nil {
		t.Fatal("removed snapshot remained accessible")
	}
	rpc("diff_state", `{"action":"drop","name":"a"}`)
	cli("branch", "checkout", "main")
	if out := cli("graph", "read", counter, "count"); !strings.Contains(out, `"value": 0`) {
		t.Fatal(out)
	}
	const wish = `{"id":"count-check","target":"chrome","selector":"counter","action":"graph.write","name":"count","value":7}`
	if out := rpc("compile_wish", `{"spec":`+wish+`}`); !strings.Contains(out, "vdp") {
		t.Fatal("Wish omitted the VDP capability")
	}
	spec := filepath.Join(root, "intent.json")
	if err := os.WriteFile(spec, []byte(wish), 0600); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(root, "generated")
	cli("wish", "compile", spec, "--out", artifact)
	cli("wish", "verify", artifact)
	if out := rpc("manage_expose", `{"action":"start","config":{"selectors":["counter"],"actions":["increment"],"topics":["state.changed"]}}`); strings.Contains(out, "token") {
		t.Fatal("MCP exposed a credential")
	}
	if json.Unmarshal([]byte(cli("expose", "status", "--credentials")), &gateway) != nil || gateway.Token == "" {
		t.Fatal("missing gateway credentials")
	}
	events, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(gateway.URL, "http")+"/events", &websocket.DialOptions{HTTPHeader: http.Header{"Authorization": {"Bearer " + gateway.Token}}})
	if err != nil {
		t.Fatal(err)
	}
	defer events.CloseNow()
	request("POST", gateway.URL+"/actions/invoke", gateway.Token, "", `{"node":"test-driver/workspace/counter","name":"increment"}`, 200)
	_, b, err := events.Read(ctx)
	if err != nil || !bytes.Contains(b, []byte(counter)) || !bytes.Contains(b, []byte(`"cell":"count"`)) {
		t.Fatalf("event: %s %v", b, err)
	}
	if err := exec.CommandContext(ctx, exe, "graph", "invoke", counter, "increment").Run(); err == nil {
		t.Fatal("overlapping VDP journals accepted")
	}
	rpc("manage_expose", `{"action":"stop"}`)
	if out := cli("graph", "read", counter, "count"); !strings.Contains(out, `"value": 0`) {
		t.Fatal(out)
	}
	report := rpc("doctor_report", "{}")
	for _, secret := range []string{info.Token, info.ControlToken, studio.Token, gateway.Token} {
		if strings.Contains(report, secret) {
			t.Fatal("doctor leaked a credential")
		}
	}
	cli("undo")
	if active, _ := sidecar.Active(ctx); active != nil {
		t.Fatal("Sidecar survived undo")
	}
}
