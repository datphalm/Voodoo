package sandbox

import (
	"net/url"
	"strings"
)

// RedactURL preserves query order and escaping when projecting endpoints in
// network summaries and clone blueprints. Never use the result for requests.
func RedactURL(raw string) string {
	main, fragment, hasFragment := strings.Cut(raw, "#")
	base, query, hasQuery := strings.Cut(main, "?")
	if strings.Contains(base, "@") {
		u, err := url.Parse(base)
		if err != nil {
			return redacted
		}
		if u.User != nil {
			u.User = nil
			base = u.String()
		}
	}
	if strings.Contains(base, "/devtools/browser/") || strings.Contains(base, "/devtools/page/") {
		return redacted
	}
	if hasQuery {
		base += "?" + RedactQuery(query)
	}
	if hasFragment {
		if strings.Contains(fragment, "=") {
			fragment = RedactQuery(fragment)
		} else {
			fragment = Redact(fragment)
		}
		base += "#" + fragment
	}
	return base
}

// RedactQuery also handles OAuth fragment parameters and encoded query keys.
func RedactQuery(query string) string {
	parts := strings.Split(query, "&")
	for i, part := range parts {
		key, value, hasValue := strings.Cut(part, "=")
		if !hasValue {
			parts[i] = Redact(key)
			continue
		}
		decoded, err := url.QueryUnescape(key)
		if err != nil {
			decoded = key
		}
		lower := strings.ToLower(decoded)
		sensitive := sensitiveName(lower)
		for _, word := range []string{"key", "auth", "pass", "sig", "code", "session", "nonce", "jwt"} {
			if strings.Contains(lower, word) {
				sensitive = true
				break
			}
		}
		v, err := url.QueryUnescape(value)
		if err != nil {
			v = value
		}
		if sensitive || len(value) > 48 && !strings.Contains(value, " ") || Redact(v) == redacted {
			parts[i] = key + "=<redacted>"
		}
	}
	return strings.Join(parts, "&")
}
