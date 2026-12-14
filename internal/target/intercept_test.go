package target

import (
	"strings"
	"testing"
)

func TestInterceptScopeAndStage(t *testing.T) {
	rule := Intercept{ResourceType: "Fetch", URL: "https://*.example.test:*/item?x=*", Stage: "Request", Body: []byte{}}
	re, _, err := rule.Compile()
	if err != nil || !re.MatchString("https://a.b.example.test:443/item?x=1") {
		t.Fatal(re, err)
	}
	for _, url := range []string{"http://a.example.test:443/item?x=1", "https://example.test:443/item?x=1", "https://example.test:443@other.test/item?x=1", "https://a.example.test:443/itemx=1"} {
		if re.MatchString(url) {
			t.Error("scope leak", url)
		}
	}
	for _, raw := range []string{"http://*/x", "https://user@h/x", "https://a.*.test/x", "https://.test/x", "http://a..b/x", "http://a:/", "http://a:0/x", "http://a:65536/x", "data:text/plain,x", "http://a/a#b", "https://a/" + strings.Repeat("*", 17)} {
		bad := rule
		bad.URL = raw
		if _, _, err := bad.Compile(); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
	for _, change := range []func(*Intercept){
		func(r *Intercept) { r.ResourceType = "Fetch*" }, func(r *Intercept) { r.ContentType = "text/plain\r\nX:1" },
		func(r *Intercept) { r.Regex = true }, func(r *Intercept) { r.Sandbox = "new" }, func(r *Intercept) { r.Sandbox = "time" },
		func(r *Intercept) { r.Body = nil }, func(r *Intercept) { r.Stage = "Unknown" }, func(r *Intercept) { r.Stage = "Response" },
	} {
		bad := rule
		change(&bad)
		if _, _, err := bad.Compile(); err == nil {
			t.Fatal(bad)
		}
	}
	rule.Stage, rule.Body, rule.Regex = "Response", nil, true
	for _, from := range []string{"[", "a*", strings.Repeat("x", 1025)} {
		rule.ReplaceFrom = from
		if _, _, err := rule.Compile(); err == nil {
			t.Errorf("unsafe response regexp %q", from)
		}
	}
	rule.ReplaceFrom = "ab+"
	if _, replacement, err := rule.Compile(); err != nil || !replacement.MatchString("abb") {
		t.Fatal(replacement, err)
	}
}
