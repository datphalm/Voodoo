package trace

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/cdp"
)

func TestCDPMetadata(t *testing.T) {
	p := &capture{key: "trace"}
	for _, tc := range []struct{ method, params, want, data string }{
		{"Network.requestWillBeSent", `{"type":"Fetch","request":{"url":"https://example.org/private","postData":"private"}}`, "wire.fetch.request", ""},
		{"Network.requestWillBeSent", `{"type":"Document"}`, "", ""},
		{"Network.responseReceived", `{"type":"XHR","response":{"status":204,"headers":{"X":"private"}}}`, "wire.fetch.response", "204"},
		{"Network.webSocketFrameSent", `{"response":{"opcode":1,"payloadData":"café"}}`, "wire.ws.sent", `{"bytes":5,"opcode":1}`},
		{"Network.webSocketFrameReceived", `{"response":{"opcode":2,"payloadData":"AQI="}}`, "wire.ws.received", `{"bytes":2,"opcode":2}`},
		{"Network.webSocketFrameReceived", `{}!`, "wire.ws.received", ""},
		{"Runtime.bindingCalled", `{"name":"wrong","payload":"{}"}`, "", ""},
		{"Runtime.bindingCalled", `{"name":"trace","payload":"{\"topic\":\"private\",\"selector\":\"#btn\"}"}`, "", ""},
		{"Runtime.bindingCalled", `{"name":"trace","payload":"{\"topic\":\"input.click\",\"selector\":\"#btn\"}"}`, "input.click", ""},
	} {
		e := p.event(cdp.CDPEvent{Method: tc.method, Params: []byte(tc.params)})
		if e.Topic != tc.want || string(e.Data) != tc.data {
			t.Fatalf("%s %s: %+v", tc.method, tc.params, e)
		}
	}
}

func TestCDPSession(t *testing.T) {
	for _, failure := range []string{"", "Target.attachToTarget", "session", "Network.enable", "Runtime.addBinding", "Page.addScriptToEvaluateOnNewDocument", "script", "Runtime.evaluate", "exception"} {
		t.Run("fail-"+failure, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			methods := make(chan []string, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
				conn, err := websocket.Accept(w, req, nil)
				if err != nil {
					t.Error(err)
					return
				}
				defer conn.CloseNow()
				var calls []string
				defer func() { methods <- calls }()
				send := func(v any) {
					b, err := json.Marshal(v)
					if err != nil {
						t.Error(err)
						return
					}
					if err = conn.Write(ctx, websocket.MessageText, b); err != nil {
						t.Error(err)
					}
				}
				var key string
				for {
					_, b, err := conn.Read(ctx)
					if err != nil {
						return
					}
					var in struct {
						ID                int
						Method, SessionID string
						Params            struct{ Name, TargetID, Identifier, Source, Expression string }
					}
					if err := json.Unmarshal(b, &in); err != nil {
						t.Error(err)
						return
					}
					calls = append(calls, in.Method)
					out := map[string]any{}
					if in.Method == failure {
						send(map[string]any{"id": in.ID, "error": map[string]any{"code": -1, "message": "fixture failure"}})
						continue
					}
					switch in.Method {
					case "Target.attachToTarget":
						if in.Params.TargetID != "page" {
							t.Error(in.Params.TargetID)
						}
						if failure != "session" {
							out["sessionId"] = "session"
						}
					case "Runtime.addBinding":
						key = in.Params.Name
					case "Page.addScriptToEvaluateOnNewDocument":
						if !strings.Contains(in.Params.Source, key) || !strings.Contains(in.Params.Source, "MutationObserver") {
							t.Error("missing page observer")
						}
						if failure != "script" {
							out["identifier"] = "init"
						}
					case "Runtime.evaluate":
						if failure == "exception" {
							out["exceptionDetails"] = map[string]string{"text": "CSP"}
						}
						if failure == "" && strings.Contains(in.Params.Expression, "MutationObserver") {
							for _, sid := range []string{"another", "session"} {
								send(map[string]any{"sessionId": sid, "method": "Runtime.bindingCalled", "params": map[string]string{"name": key, "payload": `{"topic":"input.click","selector":"#send"}`}})
							}
						}
					case "Page.removeScriptToEvaluateOnNewDocument":
						if in.Params.Identifier != "init" {
							t.Error("wrong script removed")
						}
					case "Runtime.removeBinding":
						if key != "" && key != in.Params.Name {
							t.Error("wrong observer removed")
						}
					}
					send(map[string]any{"id": in.ID, "result": out})
				}
			}))
			defer srv.Close()
			r := recorder(t, TraceFilter{Capacity: 4})
			addr := "ws" + strings.TrimPrefix(srv.URL, "http")
			if err := r.Attach(ctx, addr, "page"); failure != "" {
				if err == nil {
					t.Fatal("attached after error")
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if err := r.Attach(ctx, addr, "page"); err == nil {
					t.Fatal("double attach")
				}
				for len(r.Snapshot().Events) == 0 {
					select {
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-time.After(time.Millisecond):
					}
				}
				if events := r.Snapshot().Events; len(events) != 1 || events[0].Selector != "#send" {
					t.Fatal(events)
				}
			}
			if err := r.Close(); err != nil {
				t.Fatal(err)
			}
			if err := r.Attach(ctx, addr, "page"); err == nil {
				t.Fatal("attached to closed recorder")
			}
			select {
			case calls := <-methods:
				if failure == "" || failure == "exception" || failure == "Runtime.evaluate" {
					if !slices.Contains(calls, "Page.removeScriptToEvaluateOnNewDocument") || !slices.Contains(calls, "Runtime.removeBinding") {
						t.Error("missing cleanup", calls)
					}
				}
				if slices.Contains(calls, "Fetch.enable") {
					t.Error("tracing must not pause requests")
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
}

func TestRecoveryBinding(t *testing.T) {
	r := recorder(t, TraceFilter{})
	key := r.Binding()
	if script, err := Uninstall(key); err != nil || !strings.Contains(script, key) {
		t.Fatal(script, err)
	}
	for _, bad := range []string{"other", key + "');evil('", key + "\n", bindingPrefix + "AB", key + strings.Repeat("A", 65)} {
		if _, err := Uninstall(bad); err == nil {
			t.Fatal("invalid recovery binding", bad)
		}
	}
	if err := r.Attach(t.Context(), "ws://localhost:80", "page"); err == nil {
		t.Error("non-loopback numeral accepted")
	}
	if err := r.Attach(t.Context(), "ws://127.0.0.1:80", ""); err == nil {
		t.Error("empty page accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := r.Attach(ctx, "ws://127.0.0.1:80", "page"); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

func TestProbeLifecycle(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("Node.js is unavailable")
	}
	r := recorder(t, TraceFilter{})
	stop, err := Uninstall(r.Binding())
	if err != nil {
		t.Fatal(err)
	}
	js := `
const assert = require("node:assert/strict");
const key = "` + r.Binding() + `";
const events = [];
global.window = global.top = global;
global[key] = raw => events.push(JSON.parse(raw));
global.document = new EventTarget();
global.Element = class extends EventTarget {
  closest(){return this.password}
  getAttribute(k){return k === "id" ? "ok" : ""}
  get localName(){return "input"}
  get value(){throw Error("form value read")}
};
const button = new Element();
global.document = button;
let observers = 0, callback, tick, expire;
global.MutationObserver = class {
  constructor(cb){callback = cb}
  observe(){observers++}
  disconnect(){observers--}
};
global.requestAnimationFrame = cb => {tick=cb;return 1};
global.cancelAnimationFrame = () => {};
global.setTimeout = cb => {expire=cb;return 2};
global.clearTimeout = () => {};
const start = (` + probe + `);
start(key);
start(key);
assert.equal(observers, 1);
button.dispatchEvent(new Event("click"));
button.password = true;
button.dispatchEvent(new Event("change"));
button.password = false;
callback([{target:button}]);
tick();
assert.deepEqual(events.map(e=>e.topic), ["input.click","dom.changed"]);
assert.ok(events[0].selector.includes("ok"));
` + stop + `;
assert.equal(observers, 0);
assert.equal(window[key], undefined);
assert.equal(window[Symbol.for(key)], undefined);
window[key] = () => {throw Error("stale observer")};
button.dispatchEvent(new Event("click"));
start(key);
expire();
assert.equal(observers, 0);
assert.equal(window[key], undefined);
`
	cmd := exec.CommandContext(t.Context(), node, "-")
	cmd.Stdin = strings.NewReader(js)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("probe lifecycle: %v %s", err, out)
	}
}
