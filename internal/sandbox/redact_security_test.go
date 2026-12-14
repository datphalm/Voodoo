package sandbox

import (
	"bytes"
	"strings"
	"testing"
)

func TestRedactEndpointSecrets(t *testing.T) {
	for _, raw := range []string{
		"https://name:private@example.test/path?a=1",
		"https://private@example.test/path",
		"https://example.test/callback#code=private&ok=yes",
		"wss://example.test/socket?api-key=private",
		"https://example.test/api?x-amz-credential=private",
		"https://example.test/?session_id=private",
		"https://example.test/?%54icket=private",
		"https://example.test/?redirect=%2Fnext%3Ftoken%3Dprivate",
		"ws://127.0.0.1:1234/devtools/browser/private",
	} {
		if got := RedactURL(raw); strings.Contains(got, "private") {
			t.Error(got)
		}
	}
	const plain = "https://example.test/api/@me?locale=es&item=one%20two&item=more#content"
	if got := RedactURL(plain); got != plain {
		t.Errorf("damaged endpoint: %q", got)
	}
}

func TestRedactRoomCredentials(t *testing.T) {
	secret := "v1." + strings.Repeat("Z", 43)
	for _, raw := range []string{secret, "join " + secret, "Sec-WebSocket-Protocol: opaque", "ticket=opaque"} {
		if Redact(raw) != redacted {
			t.Errorf("failed to redact %.14s", raw)
		}
	}
	diagnostic, err := Doctor(map[string]any{
		"Sec-WebSocket-Protocol": "opaque",
		"join":                   secret,
		"headers":                []any{[]string{"X-Auth", "opaque"}, map[string]string{"header": "Ticket", "value": "opaque"}},
		"normal":                 "retained",
	})
	if err != nil || bytes.Contains(diagnostic, []byte(secret)) || bytes.Contains(diagnostic, []byte("opaque")) || !bytes.Contains(diagnostic, []byte("retained")) {
		t.Fatal("unsafe diagnostics", err)
	}
}
