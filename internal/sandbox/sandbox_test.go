package sandbox_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"voodoo/internal/sandbox"
	"voodoo/internal/target"
)

func TestCanonicalNetworkScope(t *testing.T) {
	g, err := sandbox.NewGate(3, []string{"net:2001:0DB8:0:0:0:0:0:1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range []string{"wss://[2001:db8::1]:65535/events", "https://[2001:DB8::1]:1/"} {
		if c, err := sandbox.URLCapability(u); err != nil || c != "net:2001:db8::1" || g.CheckURL(u) != nil {
			t.Errorf("%q: %q %v", u, c, err)
		}
	}
	for _, u := range []string{"wss://[2001:db8::2]/", "wss://[2001:db8::1]:0/", "file:///tmp/data"} {
		if !errors.Is(g.CheckURL(u), sandbox.ErrDenied) {
			t.Error("accepted out-of-scope URL", u)
		}
	}
}

func TestGate(t *testing.T) {
	g, err := sandbox.NewGate(3, []string{"net:EXAMPLE.test", "net:::1", "room", "dom"})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"graph", "bus", "vdp", "layer", "net", "net:evil.test", "exec", "room:other"} {
		if !errors.Is(g.Require(c), sandbox.ErrDenied) {
			t.Error("granted", c)
		}
	}
	for _, c := range []string{"dom", "net:example.test", "room"} {
		if err := g.Require(c); err != nil {
			t.Fatal(err)
		}
	}
	for _, u := range []string{"https://Example.TEST:443/path?q=ok", "ws://example.test/live", "http://[::1]:8989/"} {
		if err := g.CheckURL(u); err != nil {
			t.Error(u, err)
		}
	}
	for _, u := range []string{"https://evil.test/", "https://thing.example.test", "https://example.test.evil", "https://example.test@evil.test", "https://evil.test@example.test", "https://example.test.", "https://example.test:", "https://example.test:0", "https://example.test:65536", "file://example.test/app", "//example.test/path", "https://example.test\\@evil.test", "http://[::1%25local]/", "https://example.test%00.evil/"} {
		if !errors.Is(g.CheckURL(u), sandbox.ErrDenied) {
			t.Error("permitted", u)
		}
	}
	for _, c := range []string{"net", "net:*", "net:example.test:80", "net:127.0.0.1/path", "net:*.test", "net:", "net:.evil", "net:test..test", "net:foo%00", "net:-test", "net:test-", "vdp.exec", "graph\x00", strings.Repeat("a", 65536)} {
		if _, err := sandbox.NewGate(3, []string{c}); err == nil {
			t.Error("accepted invalid capability")
		}
	}
	var zero sandbox.Gate
	if zero.Require("dom") == nil || zero.CheckURL("https://example.test") == nil {
		t.Fatal("zero gate allowed access")
	}
	old, err := sandbox.NewGate(0, []string{"net", "bus", "state", "sidecar"})
	if err != nil || old.Require("dom") != nil || old.CheckURL("https://example.test") != nil || old.Require("layer") == nil {
		t.Fatal("legacy compatibility", err)
	}
}

func TestDoctorRedacts(t *testing.T) {
	const secret = "injected-diagnostic-value"
	data := map[string]any{
		"sessions": []target.Session{{AppID: "obsidian", KeeperToken: secret}},
		"headers":  map[string]any{"cOoKiE": []string{secret}, "SET-cookie": "session=" + secret, "Proxy-Authorization": "Basic " + secret},
		"query":    "https://sample.test/?access_token=" + secret,
		"nested":   []any{map[string]any{"api_key": secret, "clientSecret": secret, "note": "Bearer " + secret, "pArAm": "?key=" + secret}},
		"plain":    "useful",
		"multi":    []any{map[string]any{"Name": "x-api-key", "Value": secret}, []string{"Cookie", secret}},
		"socket":   "ws://127.0.0.1:9222/devtools/browser/" + secret,
		"errors":   []string{"X-Voodoo-Token: " + secret, "Authorization: Bearer " + secret, "https://u:" + secret + "@demo.test", "session_id=" + secret, "set-cookie: SID=" + secret},
		"native":   json.RawMessage(`{"safe":9007199254740993,"password":"injected-diagnostic-value"}`),
	}
	b, err := sandbox.Doctor(data)
	if err != nil || !json.Valid(b) {
		t.Fatal(err, string(b))
	}
	if bytes.Contains(b, []byte(secret)) || !bytes.Contains(b, []byte("useful")) || !bytes.Contains(b, []byte("obsidian")) || !bytes.Contains(b, []byte("9007199254740993")) {
		t.Fatalf("unsafe or damaged report %s", b)
	}
	if data["query"] != "https://sample.test/?access_token="+secret {
		t.Fatal("mutated input")
	}
}
