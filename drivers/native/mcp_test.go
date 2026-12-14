//go:build windows && amd64

package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"os/exec"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// Exercise the public MCP transport, the nested authenticated VDP process,
// and the real C fixture in a single interactive session.
func testScannerMCP(t *testing.T, exe string) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--mcp")
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	cmd.Stderr = &logs
	if err = cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = in.Close()
		if err := cmd.Wait(); err != nil {
			t.Errorf("MCP exit: %v %s", err, logs.String())
		}
	}()
	enc := json.NewEncoder(in)
	lines := bufio.NewScanner(out)
	send := func(request object) {
		t.Helper()
		if err := enc.Encode(request); err != nil {
			t.Fatal(err)
		}
	}
	sequence := int64(9007199254740992)
	request := func(method string, params object, code int) object {
		t.Helper()
		sequence++
		send(object{"jsonrpc": "2.0", "method": method, "id": sequence, "params": params})
		if !lines.Scan() {
			t.Fatalf("no MCP reply to %s: %v", method, lines.Err())
		}
		reply := nativeJSON[struct {
			ID      int64
			JSONRPC string
			Error   struct{ Code int }
			Result  object
		}](t, lines.Bytes())
		if reply.ID != sequence || reply.JSONRPC != "2.0" || reply.Error.Code != code ||
			(code == 0) != (reply.Result != nil) {
			t.Fatalf("%s: unexpected reply %s", method, lines.Text())
		}
		return reply.Result
	}
	request("tools/list", object{}, -32002)
	init := request("initialize", object{"protocolVersion": "2025-06-18", "clientInfo": object{"name": "fixture-test", "version": "1"}, "capabilities": object{}}, 0)
	if init["protocolVersion"] != "2025-06-18" {
		t.Fatal(init)
	}
	send(object{"jsonrpc": "2.0", "method": "notifications/initialized"})
	list := request("tools/list", object{}, 0)["tools"].([]any)
	var names []string
	for _, v := range list {
		tool := v.(object)
		if tool["inputSchema"].(object)["additionalProperties"] != false {
			t.Fatal("open-ended tool")
		}
		names = append(names, tool["name"].(string))
	}
	if !slices.Equal(names, []string{"scan_fields", "verify_score", "set_score", "undo_score", "export_score_recipe", "apply_score_recipe"}) {
		t.Fatal(names)
	}
	call := func(name string, args object) object {
		t.Helper()
		result := request("tools/call", object{"name": name, "arguments": args}, 0)
		if result["isError"] == true {
			t.Fatalf("%s failed: %v", name, result)
		}
		data := result["structuredContent"].(object)
		content := result["content"].([]any)[0].(object)
		text := nativeJSON[object](t, []byte(content["text"].(string)))
		if !reflect.DeepEqual(data, text) {
			t.Fatalf("inconsistent %s content", name)
		}
		return data
	}
	for _, invalid := range []object{
		{"name": "set_score", "arguments": object{"score": 1, "pid": 1}},
		{"name": "set_score", "arguments": object{"score": 1.5}},
		{"name": "set_score", "arguments": object{"score": 2147483648}},
		{"name": "scan_fields", "arguments": object{"mode": "exact"}},
		{"name": "scan_fields", "arguments": object{"mode": "changed", "value": 100}},
		{"name": "verify_score", "arguments": object{"address": 1234}},
		{"name": "apply_score_recipe", "arguments": object{"toml": "[mod]\n"}},
		{"name": "fault", "arguments": object{"kind": "illegal"}},
	} {
		request("tools/call", invalid, -32602)
	}
	// A notification carrying a tool name is not an authorized tool call.
	send(object{"jsonrpc": "2.0", "method": "tools/call", "params": object{"name": "set_score", "arguments": object{"score": 5}}})
	v := call("verify_score", object{})
	if v["verified"] != true || v["pattern"] != scoreSignature || v["score"] != float64(100) {
		t.Fatal(v)
	}
	scan := func(mode string) {
		t.Helper()
		args := object{"mode": mode}
		if mode == "exact" {
			args["value"] = 100
		}
		result := call("scan_fields", args)
		if result["matches"] != float64(1) || !reflect.DeepEqual(result["fields"], []any{"heap.score"}) {
			t.Fatal(result)
		}
	}
	check := func(res object, score, depth int) {
		t.Helper()
		if res["pending"] != float64(depth) || res["score"] != float64(score) {
			t.Fatal(res)
		}
	}
	scan("exact")
	scan("unchanged")
	check(call("set_score", object{"score": 120}), 120, 1)
	scan("increased")
	check(call("set_score", object{"score": 90}), 90, 2)
	scan("decreased")
	check(call("undo_score", object{}), 120, 1)
	scan("changed")
	doc := call("export_score_recipe", object{"score": 325})["toml"].(string)
	if !strings.Contains(doc, scoreSignature) || !strings.Contains(doc, "schema = 3") {
		t.Fatal("incorrect manifest")
	}
	check(call("apply_score_recipe", object{"toml": doc}), 325, 2)
	check(call("undo_score", object{}), 120, 1)
	check(call("undo_score", object{}), 100, 0)
	if request("tools/call", object{"name": "undo_score", "arguments": object{}}, 0)["isError"] != true {
		t.Fatal("empty undo stack accepted")
	}
	check(call("set_score", object{"score": 123}), 123, 1)
	// EOF closes VDP with a pending edit. Both subprocesses must exit cleanly.
	if err := in.Close(); err != nil {
		t.Fatal(err)
	}
	if lines.Scan() || lines.Err() != nil {
		t.Fatalf("unexpected MCP tail: %v", lines.Err())
	}
}
