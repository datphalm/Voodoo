package cdp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/target"
)

func TestRedactURL(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain",
			in:   "https://discord.com/api/v9/users/@me?with_mutuals=true",
			want: "https://discord.com/api/v9/users/@me?with_mutuals=true",
		},
		{
			name: "query params",
			in:   "https://example.com/ws?token=abc123&v=9&access_token=xyz&auth=foo&api_key=k1&key=k2&secret=s1&sig=deadbeef&keep=ok",
			want: "https://example.com/ws?token=<redacted>&v=9&access_token=<redacted>&auth=<redacted>&api_key=<redacted>&key=<redacted>&secret=<redacted>&sig=<redacted>&keep=ok",
		},
		{
			name: "case insensitive and fragment",
			in:   "https://example.com/cb?API_KEY=secretval#access_token=tokval&state=123",
			want: "https://example.com/cb?API_KEY=<redacted>#access_token=<redacted>&state=123",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := redactURL(tc.in); got != tc.want {
				t.Fatalf("redactURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestCompactHeadersRedaction(t *testing.T) {
	got := compactHeaders(map[string]any{
		"Authorization":               "Bot secret-token",
		"Cookie":                      "sid=xyz",
		"X-Discord-MFA-Authorization": "mfa-123",
		"Content-Type":                "application/json",
		"Referer":                     "https://discord.com/channels?token=abc&tab=1",
		"X-Custom-Noise":              "ignored",
	})
	if got["Authorization"] != "<redacted>" {
		t.Fatalf("Authorization = %q, want <redacted>", got["Authorization"])
	}
	if got["Cookie"] != "<redacted>" {
		t.Fatalf("Cookie = %q, want <redacted>", got["Cookie"])
	}
	if got["X-Discord-MFA-Authorization"] != "<redacted>" {
		t.Fatalf("X-Discord-MFA-Authorization = %q, want <redacted>", got["X-Discord-MFA-Authorization"])
	}
	if got["Referer"] != "https://discord.com/channels?token=<redacted>&tab=1" {
		t.Fatalf("Referer = %q", got["Referer"])
	}
	if got["Content-Type"] != "application/json" {
		t.Fatalf("Content-Type = %q", got["Content-Type"])
	}
	if _, ok := got["X-Custom-Noise"]; ok {
		t.Fatalf("expected non-kept header to be filtered")
	}
}

func TestSummarizeWSFrame(t *testing.T) {
	n, p := summarizeWSFrame(1, `{"op":1,"d":42}`)
	if n != 15 || p != `{"op":1,"d":42}` {
		t.Fatalf("text frame = (%d, %q)", n, p)
	}

	bin := []byte{0x83, 0x6c, 0x00, 0x01, 'R', 'E', 'A', 'D', 'Y', 0x00, 'g', 'u', 'i', 'l', 'd', 's'}
	bn, bp := summarizeWSFrame(2, base64.StdEncoding.EncodeToString(bin))
	if bn != len(bin) || !strings.Contains(bp, "[binary 16B]") || !strings.Contains(bp, "READY") {
		t.Fatalf("binary frame = (%d, %q)", bn, bp)
	}
}

func TestCDPMockInspectAndEval(t *testing.T) {
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/devtools/browser/test" {
			http.NotFound(w, r)
			return
		}
		conn, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer conn.Close(websocket.StatusNormalClosure, "")
		ctx := r.Context()
		for {
			_, data, err := conn.Read(ctx)
			if err != nil {
				return
			}
			var req struct {
				ID        int64          `json:"id"`
				SessionID string         `json:"sessionId"`
				Method    string         `json:"method"`
				Params    map[string]any `json:"params"`
			}
			if json.Unmarshal(data, &req) != nil {
				continue
			}
			var result any
			switch req.Method {
			case "Target.setDiscoverTargets", "Network.enable", "Runtime.enable", "Target.detachFromTarget":
				result = map[string]any{}
			case "Target.getTargets":
				result = map[string]any{
					"targetInfos": []map[string]any{
						{"targetId": "p1", "type": "page", "title": "MockApp", "url": "https://app.local/main"},
					},
				}
			case "Target.attachToTarget":
				result = map[string]any{"sessionId": "s1"}
			case "Runtime.evaluate":
				expr, _ := req.Params["expression"].(string)
				if strings.Contains(expr, "async () => (") {
					result = map[string]any{
						"result": map[string]any{
							"value": map[string]any{"type": "number", "value": 42},
						},
					}
				} else {
					result = map[string]any{
						"result": map[string]any{
							"value": map[string]any{
								"dom": map[string]any{
									"url": "https://app.local/main", "readyState": "complete",
									"totalElements": 12, "selector": "body", "matched": true, "emittedNodes": 1,
									"root": map[string]any{"tag": "body"},
								},
								"runtime": map[string]any{
									"totalCustomGlobals": 1,
									"globals":            []map[string]any{{"name": "DiscordNative", "type": "object", "preview": "{ipc}"}},
								},
							},
						},
					}
				}
			case "Network.getResponseBody":
				result = map[string]any{"body": `{"ok":true}`, "base64Encoded": false}
			}

			rep, _ := json.Marshal(map[string]any{"id": req.ID, "result": result})
			if conn.Write(ctx, websocket.MessageText, rep) != nil {
				return
			}

			if req.Method == "Runtime.enable" {
				ev1, _ := json.Marshal(map[string]any{
					"sessionId": "s1",
					"method":    "Network.requestWillBeSent",
					"params": map[string]any{
						"requestId": "r1",
						"type":      "Fetch",
						"timestamp": 10.0,
						"request": map[string]any{
							"url":     "https://api.example/v1/me?token=secret123&v=1",
							"method":  "GET",
							"headers": map[string]any{"Authorization": "Bearer abc", "Accept": "application/json"},
						},
					},
				})
				_ = conn.Write(ctx, websocket.MessageText, ev1)

				ev2, _ := json.Marshal(map[string]any{
					"sessionId": "s1",
					"method":    "Network.responseReceived",
					"params": map[string]any{
						"requestId": "r1",
						"type":      "Fetch",
						"timestamp": 10.05,
						"response":  map[string]any{"status": 200, "mimeType": "application/json"},
					},
				})
				_ = conn.Write(ctx, websocket.MessageText, ev2)

				ev3, _ := json.Marshal(map[string]any{
					"sessionId": "s1",
					"method":    "Network.loadingFinished",
					"params":    map[string]any{"requestId": "r1", "timestamp": 10.06, "encodedDataLength": 11},
				})
				_ = conn.Write(ctx, websocket.MessageText, ev3)

				ev4, _ := json.Marshal(map[string]any{
					"sessionId": "s1",
					"method":    "Network.webSocketFrameReceived",
					"params": map[string]any{
						"requestId": "ws-existing",
						"response":  map[string]any{"opcode": 1, "payloadData": `{"op":10}`},
					},
				})
				_ = conn.Write(ctx, websocket.MessageText, ev4)

				ev5, _ := json.Marshal(map[string]any{
					"sessionId": "s1",
					"method":    "Runtime.consoleAPICalled",
					"params": map[string]any{
						"type": "log",
						"args": []map[string]any{{"type": "string", "value": "hello-voodoo"}},
					},
				})
				_ = conn.Write(ctx, websocket.MessageText, ev5)
				for _, extra := range []string{
					`{"method":"Network.requestWillBeSent","params":{"requestId":"img","type":"Image","request":{"url":"https://example.test/icon"}}}`,
					`{"method":"Network.responseReceived","params":{"requestId":"img"}}`,
					`{"method":"Network.loadingFinished","params":{"requestId":"img"}}`,
					`{"method":"Network.requestWillBeSent","params":{"requestId":"blob","request":{"url":"blob:internal"}}}`,
					`{"method":"Network.requestWillBeSent","params":{"requestId":"r2","request":{"url":"https://example.test/cancel"}}}`,
					`{"method":"Network.responseReceived","params":{"requestId":"r2","type":"Document"}}`,
					`{"method":"Network.loadingFailed","params":{"requestId":"r2","canceled":true}}`,
					`{"method":"Network.loadingFailed","params":{"requestId":"unknown","errorText":"unknown"}}`,
					`{"method":"Network.requestWillBeSent","params":{"requestId":"r3","request":{"url":"https://example.test/error"}}}`,
					`{"method":"Network.loadingFailed","params":{"requestId":"r3","errorText":"unavailable"}}`,
					`{"method":"Network.webSocketCreated","params":{"requestId":"chat","url":"ws://example.test/?token=hidden"}}`,
					`{"method":"Network.webSocketFrameSent","params":{"requestId":"chat","response":{"opcode":2,"payloadData":"AAAA"}}}`,
					`{"method":"Runtime.exceptionThrown","params":{"exceptionDetails":{"exception":{"description":"bad"},"url":"https://example.test/?sig=private","lineNumber":3}}}`,
					`{"method":"Runtime.consoleAPICalled","params":{"args":[{"type":"undefined"},{"preview":{"properties":[{"name":"x","value":"y"}]}},{"type":"object","value":[1]}],"stackTrace":{"callFrames":[{"url":"https://example.test/src","lineNumber":7}]}}}`,
				} {
					frame := `{"sessionId":"s1",` + extra[1:]
					if conn.Write(ctx, websocket.MessageText, []byte(frame)) != nil {
						return
					}
				}
			}
		}
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/devtools/browser/test"
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	client, err := DialCDP(ctx, wsURL)
	if err != nil {
		t.Fatalf("DialCDP: %v", err)
	}
	defer client.Close()

	_ = client.Call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil)
	pages, err := waitEligiblePages(ctx, client, "", time.Second, false)
	if err != nil || len(pages) != 1 || pages[0].ID != "p1" {
		t.Fatalf("waitEligiblePages = (%v, %v)", pages, err)
	}

	netSum, conSum, err := captureSessionEvents(ctx, client, "s1", 120*time.Millisecond, true, true)
	if err != nil {
		t.Fatalf("captureSessionEvents: %v", err)
	}
	if netSum == nil || len(netSum.Requests) != 3 || netSum.IgnoredStatic != 1 || netSum.Requests[1].Error != "canceled" || netSum.Requests[1].Type != "Document" || netSum.Requests[2].Error != "unavailable" {
		t.Fatalf("unexpected NetSummary: %+v", netSum)
	}
	req := netSum.Requests[0]
	if req.URL != "https://api.example/v1/me?token=<redacted>&v=1" {
		t.Fatalf("URL not redacted: %q", req.URL)
	}
	if req.ReqHeaders["Authorization"] != "<redacted>" {
		t.Fatalf("Authorization not redacted: %+v", req.ReqHeaders)
	}
	if req.BodyPreview != `{"ok":true}` {
		t.Fatalf("BodyPreview = %q", req.BodyPreview)
	}
	if netSum.TotalWSFrames != 2 || netSum.WSFrames[0].URL != "<pre-existing-ws>" || netSum.WSFrames[1].URL != "ws://example.test/?token=<redacted>" || netSum.WSFrames[1].Direction != "sent" {
		t.Fatalf("WSFrames = %+v", netSum.WSFrames)
	}
	if conSum == nil || len(conSum.Entries) != 3 || conSum.Entries[0].Text != "hello-voodoo" || conSum.Entries[1].Source != "https://example.test/?sig=<redacted>:4" || conSum.Entries[2].Source != "https://example.test/src:8" || conSum.Entries[2].Text != "undefined {x: y} [1]" {
		t.Fatalf("ConsoleSummary = %+v", conSum)
	}
}

func TestIsEligiblePageTarget(t *testing.T) {
	cases := []struct {
		name string
		t    target.CDPTarget
		want bool
	}{
		{
			name: "discord splash html",
			t:    target.CDPTarget{Type: "page", Title: "Discord Updater", URL: "file:///C:/Users/letme/AppData/Local/Discord/app-1.0.9273/resources/app.asar/splash/index.html"},
			want: false,
		},
		{
			name: "discord updater title file url",
			t:    target.CDPTarget{Type: "page", Title: "Discord Updater", URL: "file:///C:/Users/letme/AppData/Local/Discord/index.html"},
			want: false,
		},
		{
			name: "blank page",
			t:    target.CDPTarget{Type: "page", URL: "about:blank"},
			want: false,
		},
		{
			name: "devtools",
			t:    target.CDPTarget{Type: "page", URL: "devtools://devtools/bundled/inspector.html"},
			want: false,
		},
		{
			name: "service worker",
			t:    target.CDPTarget{Type: "service_worker", URL: "https://discord.com/sw.js"},
			want: false,
		},
		{
			name: "discord main page",
			t:    target.CDPTarget{Type: "page", Title: "Discord", URL: "https://discord.com/channels/@me"},
			want: true,
		},
		{
			name: "obsidian custom protocol",
			t:    target.CDPTarget{Type: "page", Title: "Obsidian", URL: "app://obsidian.md/index.html"},
			want: true,
		},
	}
	for _, tc := range cases {
		if got := isEligiblePageTarget(tc.t); got != tc.want {
			t.Errorf("%s: isEligiblePageTarget(%+v) = %v, want %v", tc.name, tc.t, got, tc.want)
		}
	}
}

func TestBuildBundleDeterministicRev(t *testing.T) {
	code := "console.log('hi');"
	rev := SHA256([]byte(code))
	cfg := bundleConfig{
		App: "discord",
		Sidecar: &bundleSidecar{
			URL:   "http://127.0.0.1:17890",
			WSURL: "ws://127.0.0.1:17890",
			Token: "tok123",
		},
	}
	b1 := buildBundle("hud.js", code, rev, cfg)
	b2 := buildBundle("hud.js", code, rev, cfg)
	if b1 != b2 || !strings.Contains(b1, rev) || !strings.Contains(b1, "voodoo://hud.js") ||
		!strings.Contains(b1, `"app":"discord"`) || !strings.Contains(b1, `"http://127.0.0.1:17890"`) {
		t.Fatalf("unexpected bundle output")
	}
}

func TestSelectedRunner(t *testing.T) {
	page := target.CDPTarget{Type: "page", ID: "exact-tab", URL: "chrome://dino/"}
	for _, tc := range []struct {
		app, tab       string
		isolated, want bool
	}{{"chrome", page.ID, true, true}, {"chrome", "", true, false}, {"chrome", "exact", true, false}, {"chrome", page.ID, false, false}, {"edge", page.ID, true, false}} {
		res := &target.AttachResult{AppID: tc.app, Isolated: tc.isolated, Targets: []target.CDPTarget{page}}
		err := SelectTab(t.Context(), res, target.AttachOptions{Tab: tc.tab}, true)
		if (err == nil) != tc.want {
			t.Errorf("%+v: %v", tc, err)
		}
	}
	for _, url := range []string{page.URL, "chrome-error://chromewebdata/", "chrome://settings/", "chrome://dino/?x=1"} {
		page.URL = url
		if isEligiblePageTarget(page) || url != "chrome://dino/" && (selectedRunner(page, page.ID, true) || ValidateURL(url) == nil) {
			t.Error("unexpected internal page", url)
		}
	}
}

func TestInspectionBounds(t *testing.T) {
	if isTextExchange("Image", "image/jpeg") || !isTextExchange("Other", "application/json") || isTextExchange("XHR", "application/octet-stream") {
		t.Fatal("body classification")
	}
	if x := truncatePreview("  🚀🚀🚀\r\n", 4); x != "🚀🚀🚀" {
		t.Fatal(x)
	}
	if x := truncatePreview("Đường🚀", 5); x != "Đư..." {
		t.Fatal(x)
	}
	if x := extractPrintableTokens([]byte("alpha\x00beta\x00gamma"), 4, 1); len(x) != 1 || x[0] != "alpha" {
		t.Fatal(x)
	}
	if n, s := summarizeWSFrame(2, "!"); n != 1 || s != "!" {
		t.Fatal(n, s)
	}
	if n, s := summarizeWSFrame(2, strings.Repeat("A", 80)); n != 60 || !strings.Contains(s, "hex:"+strings.Repeat("0", 48)+"]") {
		t.Fatal(n, s)
	}
	if got := redactQueryPairs("flag&%zz=bad&%74oken=private"); got != "flag&%zz=bad&%74oken=<redacted>" {
		t.Fatal(got)
	}
	h := map[string]any{"X-ignore": "none"}
	if compactHeaders(h) != nil {
		t.Fatal("unlisted header")
	}
	for i := range 12 {
		h["X-KEY-"+string(rune('a'+i))] = "not for logs"
	}
	if got := compactHeaders(h); len(got) != 10 || got["X-KEY-a"] != "<redacted>" {
		t.Fatal(got)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := captureSessionEvents(ctx, &CDPClient{}, "", time.Second, false, false); err != context.Canceled {
		t.Fatal(err)
	}
}

func TestInFlightCallsOnDisconnect(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		for i := 0; i < 11; i++ {
			_, raw, err := c.Read(ctx)
			if err != nil {
				return
			}
			var req cdpRequest
			if err = json.Unmarshal(raw, &req); err != nil {
				return
			}
			if i < 3 {
				data := []string{
					`{"id":1,"error":{"code":-1,"message":"Cannot find context","data":"first attempt"}}`,
					`{"id":2,"result":{"result":{"value":42}}}`,
					`{"id":3,"error":{"code":-2,"message":"request failed"}}`,
				}
				if i == 0 {
					_ = c.Write(ctx, websocket.MessageText, []byte("{"))
				}
				if c.Write(ctx, websocket.MessageText, []byte(data[i])) != nil {
					return
				}
			}
		}
	}))
	defer server.Close()
	c, err := DialCDP(ctx, "ws"+strings.TrimPrefix(server.URL, "http"))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var got int
	if err = evalScriptWithRetry(ctx, c, "target", "42", &got, 2); err != nil || got != 42 {
		t.Fatal(got, err)
	}
	if err = c.Call(ctx, "", "fail", nil, nil); err == nil || err.Error() != "CDP -2: request failed" {
		t.Fatal(err)
	}
	if err = c.Call(ctx, "", "bad", func() {}, nil); err == nil {
		t.Fatal("unencodable request")
	}
	errs := make(chan error, 8)
	for range 8 {
		go func() { errs <- c.Call(ctx, "", "wait", nil, nil) }()
	}
	for range 8 {
		if err := <-errs; err == nil || ctx.Err() != nil {
			t.Fatal("pending request was lost", err)
		}
	}
	select {
	case <-c.Done():
	case <-ctx.Done():
		t.Fatal("reader did not exit")
	}
	if _, err = waitEligiblePages(ctx, c, "", time.Second, false); err == nil {
		t.Fatal("closed transport")
	}
	if _, _, err := captureSessionEvents(ctx, c, "", time.Second, true, false); err == nil {
		t.Fatal("missing network error")
	}
	if _, _, err := captureSessionEvents(ctx, c, "", time.Second, false, true); err == nil {
		t.Fatal("missing console error")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pending) != 0 {
		t.Fatal("calls survived shutdown")
	}
}
