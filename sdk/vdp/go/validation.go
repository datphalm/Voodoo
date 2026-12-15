package vdp

import (
	json "encoding/json/v2"
	"strings"
	"unicode/utf8"
)

func validSession(session, token string) bool {
	return len(session) > 0 && len(session) <= 128 && len(token) >= 16 && len(token) <= 512 &&
		utf8.ValidString(session) && utf8.ValidString(token) && !strings.ContainsAny(session+token, "\x00\r\n")
}

// Mirror the host's registration constraints without depending on a host package.
func validCapabilities(name string, methods []string) bool {
	if name == "" || len(name) > 128 || name == "." || name == ".." {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	seen := make(map[string]bool, len(methods))
	for _, m := range methods {
		if m == "" || len(m) > 128 || !utf8.ValidString(m) || m != strings.TrimSpace(m) || seen[m] {
			return false
		}
		seen[m] = true
	}
	return seen["state.subscribe"] == seen["state.unsubscribe"]
}

// Inspect the original number token so null, negative zero and decimal
// spellings cannot match revision zero. Keep ordinary numbers compatible
// with Object handlers and preserve large unsigned revisions exactly.
func validRevision(req request, p Object) bool {
	if _, present := p["expected"]; !present || req.Method != "state.write" {
		return true
	}
	var check struct {
		Expected *uint64 `json:"expected"`
	}
	if json.Unmarshal(req.Params, &check) != nil || check.Expected == nil {
		return false
	}
	if *check.Expected > 1<<53-1 {
		p["expected"] = *check.Expected
	}
	return true
}
