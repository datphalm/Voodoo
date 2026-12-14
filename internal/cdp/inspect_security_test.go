package cdp

import (
	"strings"
	"testing"

	"voodoo/internal/target"
)

func TestDiagnosticPageHidesSecrets(t *testing.T) {
	page := target.CDPTarget{ID: "id", Title: "token=private", URL: "https://app.test/?access_token=private", WebSocketDebuggerURL: "ws://127.0.0.1:9222/devtools/page/private"}
	got := diagnosticPage(page)
	if got.ID != page.ID || strings.Contains(got.URL+got.Title+got.WebSocketDebuggerURL, "private") {
		t.Fatal("unsafe diagnostic page")
	}
}

func TestInspectHidesProtocolAndFrameCredentials(t *testing.T) {
	h := compactHeaders(map[string]any{
		"Sec-WebSocket-Protocol": "voodoo.v1, token.private",
		"Location":               "https://private@example.test/callback?ticket=private",
		"X-Signature":            "private",
	})
	for k, v := range h {
		if strings.Contains(v, "private") {
			t.Error("leaked", k)
		}
	}
	s := `{"authorization":"Bearer private"}`
	n, preview := summarizeWSFrame(1, s)
	if n != len(s) || strings.Contains(preview, "private") {
		t.Error("unsafe frame preview")
	}
}
