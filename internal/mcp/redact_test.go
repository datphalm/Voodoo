package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"voodoo/internal/modpkg"
	"voodoo/internal/target"
)

const (
	tabOne   = "A764B22C11A080127BC162DD6EDDEEA8"
	tabTwo   = "a1b2c3d4a1b2c3d4a1b2c3d4a1b2c3d4"
	secretID = "abcdefabcdefabcdefabcdefabcdefab"
)

type tabDriver struct{ *stubDriver }

func fixtureTab(id string) target.CDPTarget {
	return target.CDPTarget{ID: id, Type: "page", Title: secretID, URL: "https://example.test/?token=private", WebSocketDebuggerURL: "ws://127.0.0.1/devtools/page/private"}
}

func (d tabDriver) Attach(context.Context, target.App, target.AttachOptions) (*target.AttachResult, error) {
	other := fixtureTab(tabTwo)
	other.Type = "webview"
	return &target.AttachResult{Targets: []target.CDPTarget{fixtureTab(tabOne), other}, BrowserWSURL: "ws://127.0.0.1/devtools/browser/private"}, nil
}

func (d tabDriver) Inspect(_ context.Context, _ target.App, opts target.InspectOptions) (*target.InspectResult, error) {
	if opts.Attach.Tab != tabOne {
		return nil, fmt.Errorf("unknown tab %s", opts.Attach.Tab)
	}
	return &target.InspectResult{Page: fixtureTab(tabOne), OtherPages: []target.CDPTarget{fixtureTab(tabTwo)}, DOM: &target.DOMSummary{Root: &target.DOMNode{ID: secretID}}}, nil
}

func (d tabDriver) Eval(_ context.Context, _ target.App, opts target.EvalOptions) (*target.EvalResult, error) {
	if opts.Attach.Tab != tabTwo {
		return nil, fmt.Errorf("unknown tab %s", opts.Attach.Tab)
	}
	return &target.EvalResult{Page: fixtureTab(tabTwo), Value: json.RawMessage(fmt.Sprintf(`{"page":{"type":"page","id":%q},"id":%q,"apiKey":"private","n":9007199254740993}`, secretID, secretID))}, nil
}

func TestCDPTabSelectorRoundTrip(t *testing.T) {
	isolateStateDir(t)
	for _, version := range []string{"", "2025-03-26", "2025-06-18"} {
		t.Run(version, func(t *testing.T) {
			d := tabDriver{&stubDriver{}}
			call := func(tool, args string) json.RawMessage {
				t.Helper()
				input := ""
				if version != "" {
					input = fmt.Sprintf(`{"id":1,"method":"initialize","params":{"protocolVersion":%q}}`+"\n", version)
				}
				input += fmt.Sprintf(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":%q,"arguments":%s}}`, tool, args)
				var out bytes.Buffer
				if err := Serve(t.Context(), strings.NewReader(input), &out, d, fixtureApp); err != nil {
					t.Fatal(err)
				}
				for _, unsafe := range []string{secretID, "private", "/devtools/"} {
					if strings.Contains(out.String(), unsafe) {
						t.Fatalf("%s leaked protected fields", tool)
					}
				}
				dec := json.NewDecoder(&out)
				if version != "" {
					if err := dec.Decode(new(any)); err != nil {
						t.Fatal(err)
					}
				}
				var reply struct {
					Result callToolResult
					Error  *rpcError
				}
				if err := dec.Decode(&reply); err != nil || reply.Error != nil || reply.Result.IsError || len(reply.Result.Content) != 1 {
					t.Fatalf("call %s: %v, %+v", tool, err, reply)
				}
				raw := json.RawMessage(reply.Result.Content[0].Text)
				if version == "2025-06-18" && !bytes.Equal(raw, reply.Result.StructuredContent) {
					t.Fatal("text and structured selector differ")
				}
				return raw
			}

			var attach target.AttachResult
			if err := json.Unmarshal(call("attach_app", `{"app":"fixture"}`), &attach); err != nil || len(attach.Targets) != 2 || attach.Targets[0].ID != tabOne || attach.Targets[1].ID != tabTwo {
				t.Fatal(err, attach)
			}
			var inspect target.InspectResult
			if err := json.Unmarshal(call("inspect_runtime", fmt.Sprintf(`{"app":"fixture","tab":%q}`, attach.Targets[0].ID)), &inspect); err != nil || inspect.Page.ID != tabOne || len(inspect.OtherPages) != 1 || inspect.OtherPages[0].ID != tabTwo || inspect.DOM.Root.ID != "[redacted]" {
				t.Fatal(err, inspect)
			}
			var eval target.EvalResult
			if err := json.Unmarshal(call("eval_in_app", fmt.Sprintf(`{"app":"fixture","expression":"void 0","tab":%q}`, inspect.OtherPages[0].ID)), &eval); err != nil || eval.Page.ID != tabTwo || !bytes.Contains(eval.Value, []byte("9007199254740993")) {
				t.Fatal(err, eval)
			}
			out, rpcErr := handleToolCall(t.Context(), "eval_in_app", []byte(fmt.Sprintf(`{"app":"fixture","expression":"void 0","tab":%q}`, secretID)), d, fixtureApp)
			if rpcErr != nil || !out.(callToolResult).IsError || strings.Contains(out.(callToolResult).Content[0].Text, secretID) {
				t.Fatal("tab exposed in error")
			}
		})
	}
}

func TestRedactionOnlyRestoresTypedTabFields(t *testing.T) {
	injected := &target.InjectResult{Pages: []target.InjectedPage{{TargetID: tabOne, ScriptID: secretID}}}
	for _, src := range []any{injected, &modpkg.ApplyResult{Targets: []*target.InjectResult{nil, injected}}, &modpkg.HealReport{Page: fixtureTab(tabOne)}} {
		data, err := redactedResult(src)
		if err != nil || !bytes.Contains(data, []byte(tabOne)) || bytes.Contains(data, []byte(secretID)) {
			t.Fatalf("typed selection: %s %v", data, err)
		}
	}
	for _, src := range []any{
		&target.EvalResult{Page: fixtureTab(secretID + "1")},
		&target.AttachResult{Targets: []target.CDPTarget{{Type: "worker", ID: secretID}}},
		map[string]any{"page": fixtureTab(secretID)},
	} {
		data, err := redactedResult(src)
		if err != nil || bytes.Contains(data, []byte(secretID)) {
			t.Fatalf("untrusted field: %s %v", data, err)
		}
	}
}
