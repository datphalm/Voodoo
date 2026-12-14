package cdp

import (
	"strings"
	"testing"
)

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
