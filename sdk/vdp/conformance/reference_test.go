package conformance

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"voodoo/internal/graph"
	host "voodoo/internal/vdp"
)

const (
	lampRef    = `{"node":"lamp","name":"power"}`
	turnOn     = `{"cell":` + lampRef + `,"value":true}`
	watchLamp  = `{"id":"w","filter":{"selector":{}}}`
	cancelLamp = `{"id":"w"}`
)

// TestReferenceDrivers runs the shared driver suite and named interoperability
// cases against each shipped entry point. Count leaf subtests only. Parent
// groups and the original multi-language TestSDKs are deliberately excluded.
func TestReferenceDrivers(t *testing.T) {
	for _, language := range []string{"Go", "Python", "TypeScript"} {
		t.Run(language, func(t *testing.T) {
			var cmd []string
			switch language {
			case "Go":
				bin := filepath.Join(t.TempDir(), "demo.exe")
				if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, "../../../examples/drivers/demo").CombinedOutput(); err != nil {
					t.Fatalf("%v: %s", err, out)
				}
				cmd = []string{bin, "--stdio"}
			case "Python":
				cmd = command(t, language, false)
				cmd[len(cmd)-1] = "../python/example_driver.py"
			case "TypeScript":
				cmd = []string{tool(t, "node"), "../ts/example_driver.js"}
			}
			checkDriver(t, cmd)
			t.Run("handshake", func(t *testing.T) { checkHandshake(t, cmd) })
			t.Run("envelope", func(t *testing.T) { checkEnvelope(t, cmd) })
			t.Run("ids", func(t *testing.T) { checkIDs(t, cmd) })
			t.Run("arguments", func(t *testing.T) { checkArguments(t, cmd) })
			events := append(cmd, "--events")
			t.Run("filters", func(t *testing.T) { checkFilters(t, events) })
			t.Run("subscriptions", func(t *testing.T) { checkSubscriptions(t, events) })
			t.Run("lifecycle", func(t *testing.T) { checkLifecycle(t, events) })
		})
	}
}

func only(t *testing.T, out *bytes.Buffer) {
	t.Helper()
	if out.Len() != 0 {
		t.Fatalf("%d unexpected bytes after last response", out.Len())
	}
}

func checkHandshake(t *testing.T, cmd []string) {
	const session = `"session":"demo"`
	const version = `"version":1`
	const token = `"token":"0123456789abcdef"`
	for _, tc := range []struct{ name, old, new string }{
		{"version 0", version, `"version":0`}, {"version 2", version, `"version":2`},
		{"version bool", version, `"version":true`}, {"version exponent", version, `"version":1e0`},
		{"version string", version, `"version":"1"`}, {"missing version", version + ",", ""},
		{"empty session", session, `"session":""`}, {"missing session", session + ",", ""},
		{"session type", session, `"session":123`}, {"missing token", "," + token, ""},
		{"token type", token, `"token":null`}, {"unknown parameter", token, token + `,"driver":"demo"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := frame(strings.Replace(hello[4:], tc.old, tc.new, 1))
			out := runSDK(t, cmd, strings.NewReader(bad+hello), false)
			response(t, out, "1", -32001)
			only(t, out)
		})
	}
}

func checkEnvelope(t *testing.T, cmd []string) {
	for _, tc := range []struct{ name, old, new string }{
		{"missing version", `"jsonrpc":"2.0",`, ""}, {"wrong version", `"2.0"`, `"1.0"`},
		{"missing ID", `"id":"☀",`, ""}, {"boolean ID", `"☀"`, "true"},
		{"object ID", `"☀"`, "{}"}, {"floating ID", `"☀"`, "1.0"},
		{"positive overflow", `"☀"`, "9223372036854775808"},
		{"missing method", `"method":"graph.query",`, ""}, {"empty method", `"graph.query"`, `""`},
		{"trailing whitespace", `"graph.query"`, `"graph.query "`},
		{"missing params", `,"params":{}`, ""}, {"null params", "{}", "null"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bad := frame(strings.Replace(query[4:], tc.old, tc.new, 1))
			out := runSDK(t, cmd, strings.NewReader(hello+bad+query), false)
			response(t, out, "1", 0)
			only(t, out)
		})
	}
}

func checkIDs(t *testing.T, cmd []string) {
	cases := []struct{ name, id string }{
		{"negative zero", "-0"}, {"zero", "0"}, {"lower limit", "-9223372036854775808"}, {"upper limit", "9223372036854775807"},
		{"outside binary64", "9007199254740993"}, {"empty", `""`}, {"numeric string", `"9007199254740993"`},
		{"escaped slash", `"a\/b"`}, {"unicode escape", `"\u0061"`}, {"surrogate pair", `"\ud83d\udca1"`},
		{"quotes and braces", `"a\\\"{}[]"`}, {"UTF8 limit", `"` + strings.Repeat("界", 42) + `"`},
	}
	var input strings.Builder
	input.WriteString(hello)
	for _, tc := range cases {
		input.WriteString(request(tc.id, "state.read", lampRef))
	}
	out := runSDK(t, cmd, strings.NewReader(input.String()), true)
	response(t, out, "1", 0)
	for _, tc := range cases {
		// Consume the whole pipeline even when -run selects one assertion.
		f := readReply(t, out)
		t.Run(tc.name, func(t *testing.T) {
			checkReply(t, f, tc.id, 0)
			assertCell(t, f.Result, false, 0)
		})
	}
	only(t, out)
}

func assertCell(t *testing.T, raw json.RawMessage, value bool, revision uint64) {
	t.Helper()
	var got graph.StateCell
	if err := json.Unmarshal(raw, &got); err != nil || !got.Writable || got.Name != "power" || got.Revision != revision || string(got.Value) != strconv.FormatBool(value) {
		t.Fatalf("bad lamp state %s: %v", raw, err)
	}
}

func checkArguments(t *testing.T, cmd []string) {
	const read, write, undo = "state.read", "state.write", "rollback"
	cases := []struct{ name, method, params string }{
		{"no reference", read, "{}"}, {"read missing name", read, `{"node":"lamp"}`},
		{"read missing node", read, `{"name":"power"}`}, {"unknown cell", read, `{"node":"lamp","name":"level"}`},
		{"unknown node", read, `{"node":"other","name":"power"}`}, {"qualified node", read, `{"node":"demo/lamp","name":"power"}`},
		{"wrong name type", read, `{"node":"lamp","name":1}`},
		{"missing cell", write, `{"value":true}`}, {"missing value", write, `{"cell":` + lampRef + `}`},
		{"unknown write node", write, strings.Replace(turnOn, "lamp", "other", 1)},
		{"unknown write cell", write, strings.Replace(turnOn, "power", "level", 1)},
		{"array cell", write, `{"cell":[],"value":true}`}, {"null cell", write, `{"cell":null,"value":true}`},
		{"null value", write, `{"cell":` + lampRef + `,"value":null}`}, {"numeric value", write, `{"cell":` + lampRef + `,"value":1}`},
		{"object value", write, `{"cell":` + lampRef + `,"value":{"nested":true}}`}, {"array value", write, `{"cell":` + lampRef + `,"value":[true]}`},
		{"future revision", write, `{"cell":` + lampRef + `,"value":true,"expected":1}`},
		{"negative revision", write, `{"cell":` + lampRef + `,"value":true,"expected":-1}`},
		{"uint64 limit", write, `{"cell":` + lampRef + `,"value":true,"expected":18446744073709551615}`},
		{"missing receipt", undo, "{}"}, {"empty receipt", undo, `{"undoId":""}`},
		{"numeric receipt", undo, `{"undoId":1}`}, {"extra rollback field", undo, `{"undoId":"1","extra":0}`},
	}
	var input strings.Builder
	input.WriteString(hello)
	for i, tc := range cases {
		input.WriteString(request(strconv.Itoa(2*i+2), tc.method, tc.params))
		input.WriteString(request(strconv.Itoa(2*i+3), read, lampRef))
	}
	out := runSDK(t, cmd, strings.NewReader(input.String()), true)
	response(t, out, "1", 0)
	for i, tc := range cases {
		f, state := readReply(t, out), readReply(t, out)
		t.Run(tc.name, func(t *testing.T) {
			checkReply(t, f, strconv.Itoa(2*i+2), -32602)
			checkReply(t, state, strconv.Itoa(2*i+3), 0)
			assertCell(t, state.Result, false, 0)
		})
	}
	only(t, out)
}

func notification(t *testing.T, out *bytes.Buffer, subscription string, seq uint64, value bool) {
	t.Helper()
	f, err := host.ReadFrame(out)
	var msg host.Event
	if err != nil || f.Method != host.MethodEvent || len(f.ID) != 0 || json.Unmarshal(f.Params, &msg) != nil ||
		msg.Subscription != subscription || msg.Event.Sequence != seq || msg.Event.Topic != "lamp.power" || msg.Event.Node != "lamp" || msg.Event.Cell != "power" {
		t.Fatalf("unexpected event %+v: %v", f, err)
	}
	assertCell(t, msg.Event.Data, value, seq)
}

func checkFilters(t *testing.T, cmd []string) {
	for _, tc := range []struct {
		name, filter string
		match        bool
	}{
		{"unfiltered", `{"selector":{}}`, true},
		{"topic", `{"selector":{},"topics":["lamp.power"]}`, true},
		{"topic wildcard", `{"selector":{},"topics":["lamp.*"]}`, true},
		{"any topic", `{"selector":{},"topics":["*"]}`, true},
		{"other topic", `{"selector":{},"topics":["lamp.brightness"]}`, false},
		{"topic list", `{"selector":{},"topics":["other","lamp.power"]}`, true},
		{"cell", `{"selector":{},"cells":[` + lampRef + `]}`, true},
		{"other cell", `{"selector":{},"cells":[{"node":"lamp","name":"level"}]}`, false},
		{"provider", `{"selector":{"provider":"demo"}}`, true},
		{"other provider", `{"selector":{"provider":"other"}}`, false},
		{"kind", `{"selector":{"kind":"vdp"}}`, true}, {"other kind", `{"selector":{"kind":"uia"}}`, false},
		{"switch", `{"selector":{"css":"switch[kind=vdp]"}}`, true},
		{"other role", `{"selector":{"css":"button"}}`, false},
		{"attributes", `{"selector":{"attributes":{"unknown":true}}}`, false},
		{"combined", `{"selector":{"provider":"demo","kind":"vdp"},"topics":["lamp.*"],"cells":[` + lampRef + `]}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			input := hello + request("2", host.MethodSubscribe, `{"id":"w","filter":`+tc.filter+`}`) +
				request("3", host.MethodWrite, turnOn) + request("4", host.MethodUnsubscribe, cancelLamp) +
				request("5", host.MethodWrite, turnOn) + closeFrame
			out := runSDK(t, cmd, strings.NewReader(input), true)
			response(t, out, "1", 0)
			response(t, out, "2", 0)
			if tc.match {
				notification(t, out, "w", 1, true)
			}
			response(t, out, "3", 0)
			response(t, out, "4", 0)
			response(t, out, "5", 0)
			response(t, out, "2", 0)
			only(t, out)
		})
	}
}

func checkSubscriptions(t *testing.T, cmd []string) {
	const sub, unsub = "state.subscribe", "state.unsubscribe"
	cases := []struct{ name, method, params string }{
		{"empty ID", sub, `{"id":"","filter":{"selector":{}}}`},
		{"long ID", sub, `{"id":"` + strings.Repeat("界", 43) + `","filter":{"selector":{}}}`},
		{"numeric ID", sub, `{"id":1,"filter":{"selector":{}}}`},
		{"missing filter", sub, `{"id":"other"}`},
		{"missing selector", sub, `{"id":"other","filter":{}}`},
		{"array selector", sub, `{"id":"other","filter":{"selector":[]}}`},
		{"unknown member", sub, `{"id":"other","filter":{"selector":{},"extra":true}}`},
		{"empty topic", sub, `{"id":"other","filter":{"selector":{},"topics":[""]}}`},
		{"null topics", sub, `{"id":"other","filter":{"selector":{},"topics":null}}`},
		{"not a cell", sub, `{"id":"other","filter":{"selector":{},"cells":[false]}}`},
		{"missing cell name", sub, `{"id":"other","filter":{"selector":{},"cells":[{"node":"lamp"}]}}`},
		{"duplicate ID", sub, watchLamp},
		{"missing cancellation ID", unsub, "{}"},
		{"unknown cancellation", unsub, `{"id":"other"}`},
		{"extra cancellation field", unsub, `{"id":"w","extra":true}`},
		{"numeric cancellation", unsub, `{"id":1}`},
	}
	var input strings.Builder
	input.WriteString(hello + request("2", sub, watchLamp))
	for i, tc := range cases {
		input.WriteString(request(strconv.Itoa(i+3), tc.method, tc.params))
	}
	input.WriteString(request("100", host.MethodWrite, turnOn) + request("101", unsub, cancelLamp))
	out := runSDK(t, cmd, strings.NewReader(input.String()), true)
	response(t, out, "1", 0)
	response(t, out, "2", 0)
	for i, tc := range cases {
		f := readReply(t, out)
		t.Run(tc.name, func(t *testing.T) { checkReply(t, f, strconv.Itoa(i+3), -32602) })
	}
	notification(t, out, "w", 1, true)
	response(t, out, "100", 0)
	response(t, out, "101", 0)
	only(t, out)
}

func checkLifecycle(t *testing.T, cmd []string) {
	open := func(t *testing.T) *host.Client {
		t.Helper()
		c, err := host.Start(t.Context(), cmd[0], cmd[1:]...)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := c.Close(); err != nil {
				t.Error(err)
			}
		})
		return c
	}
	t.Run("capabilities", func(t *testing.T) {
		w := open(t).Welcome()
		if w.Driver != "demo" || w.Version != 1 || len(w.Capabilities) != 6 || w.Capabilities[4].Name != host.MethodSubscribe || w.Capabilities[5].Name != host.MethodUnsubscribe {
			t.Fatal(w)
		}
	})
	t.Run("limit and reuse", func(t *testing.T) {
		var input strings.Builder
		input.WriteString(hello)
		for i := range 65 {
			p := fmt.Sprintf(`{"id":"watch%d","filter":{"selector":{}}}`, i)
			input.WriteString(request(strconv.Itoa(i+2), host.MethodSubscribe, p))
		}
		input.WriteString(request("67", host.MethodUnsubscribe, `{"id":"watch0"}`) + request("68", host.MethodSubscribe, watchLamp))
		out := runSDK(t, cmd, strings.NewReader(input.String()), true)
		for i := 1; i <= 65; i++ {
			response(t, out, strconv.Itoa(i), 0)
		}
		response(t, out, "66", -32602)
		response(t, out, "67", 0)
		response(t, out, "68", 0)
		only(t, out)
	})
	t.Run("rollback emits restored state", func(t *testing.T) {
		input := hello + request("2", host.MethodSubscribe, watchLamp) + request("3", host.MethodWrite, turnOn) + request("4", host.MethodRollback, `{"undoId":"1"}`)
		out := runSDK(t, cmd, strings.NewReader(input), true)
		response(t, out, "1", 0)
		response(t, out, "2", 0)
		notification(t, out, "w", 1, true)
		response(t, out, "3", 0)
		notification(t, out, "w", 2, false)
		response(t, out, "4", 0)
		only(t, out)
	})
	t.Run("invalid write is silent", func(t *testing.T) {
		input := hello + request("2", host.MethodSubscribe, watchLamp) + request("3", host.MethodWrite, "{}") + closeFrame
		out := runSDK(t, cmd, strings.NewReader(input), true)
		response(t, out, "1", 0)
		response(t, out, "2", 0)
		response(t, out, "3", -32602)
		response(t, out, "2", 0)
		only(t, out)
	})
	t.Run("client cancellation", func(t *testing.T) {
		c := open(t)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		events, err := c.Subscribe(ctx, graph.Subscription{})
		if err != nil {
			t.Fatal(err)
		}
		cancel()
		select {
		case _, ok := <-events:
			if ok {
				t.Error("unexpected event")
			}
		case <-time.After(15 * time.Second):
			t.Fatal("canceled stream stayed open")
		}
		if _, err := c.Query(t.Context(), graph.Selector{}); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("close ends all streams", func(t *testing.T) {
		c := open(t)
		first, err := c.Subscribe(t.Context(), graph.Subscription{})
		if err != nil {
			t.Fatal(err)
		}
		second, err := c.Subscribe(t.Context(), graph.Subscription{})
		if err != nil {
			t.Fatal(err)
		}
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
		for _, ch := range []<-chan graph.Event{first, second} {
			select {
			case _, ok := <-ch:
				if ok {
					t.Fatal("unexpected event")
				}
			default:
				t.Fatal("active stream after close")
			}
		}
	})
}
