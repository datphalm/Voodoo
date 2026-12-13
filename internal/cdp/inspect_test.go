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
	pages, err := waitEligiblePages(ctx, client, "", time.Second)
	if err != nil || len(pages) != 1 || pages[0].ID != "p1" {
		t.Fatalf("waitEligiblePages = (%v, %v)", pages, err)
	}

	netSum, conSum, err := captureSessionEvents(ctx, client, "s1", 120*time.Millisecond, true, true)
	if err != nil {
		t.Fatalf("captureSessionEvents: %v", err)
	}
	if netSum == nil || len(netSum.Requests) != 1 {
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
	if netSum.TotalWSFrames != 1 || netSum.WSFrames[0].URL != "<pre-existing-ws>" {
		t.Fatalf("WSFrames = %+v", netSum.WSFrames)
	}
	if conSum == nil || len(conSum.Entries) != 1 || conSum.Entries[0].Text != "hello-voodoo" {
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
