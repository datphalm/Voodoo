package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

const redacted = "[redacted]"

var textSecret = regexp.MustCompile("(?i)v1\\.[a-z0-9_-]{43}|(?:voodoo\\.v1,|sec-websocket-protocol:)|(?:bearer|basic|digest)\\s+[^\\s]+|(?:token|cookie|secret|auth(?:orization)?|pass(?:word|wd|phrase)|credential|private[-_ ]?key|api[-_ ]?key|access[-_ ]?key|signature|ticket|session[-_ ]?id|[?&](?:key|sid|sig|code)|/devtools/(?:browser|page))\\W{1,8}\\S|://[^/\\s]*@|[a-f0-9]{32,}|eyJ[A-Za-z0-9_-]+\\.[A-Za-z0-9_-]+\\.|-----BEGIN [A-Z ]*PRIVATE KEY-----")

func plainSafe(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

// Every alternative in textSecret except a run of 32 hexadecimal digits
// needs a non-word byte. Keep non-ASCII text on the Unicode regexp path.
func Redact(s string) string {
	if plainSafe(s) {
		if len(s) >= 32 && hasHexToken(s) {
			return redacted
		}
		return s
	}
	if textSecret.MatchString(s) {
		return redacted
	}
	return s
}

func hasHexToken(s string) bool {
	run := 0
	for i := range len(s) {
		c := s[i]
		if c >= '0' && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F' {
			run++
			if run == 32 {
				return true
			}
		} else {
			run = 0
		}
	}
	return false
}

func Doctor(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	doc, err := scrubJSON(raw)
	if err != nil {
		return nil, err
	}
	return json.MarshalIndent(doc, "", "  ")
}

// RedactJSON applies the same limits and field policy as Doctor to one
// already-encoded event. Return compact, independent bytes for live streams.
func RedactJSON(raw json.RawMessage) (json.RawMessage, error) {
	doc, err := scrubJSON(raw)
	if err != nil {
		return nil, err
	}
	return json.Marshal(doc)
}

func scrubJSON(raw []byte) (any, error) {
	if len(raw) > 8<<20 {
		return nil, errors.New("diagnostics exceed 8 MiB")
	}
	if !utf8.Valid(raw) {
		return nil, errors.New("invalid UTF-8 in diagnostics")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	if len(bytes.Trim(raw[dec.InputOffset():], " \t\r\n")) != 0 {
		return nil, errors.New("trailing data in diagnostics")
	}
	return scrub(doc, 0), nil
}

// Normalize field names once. A short key such as "sig" must match the
// entire name, while "signature" can also be part of a compound key.
func sensitiveName(s string) bool {
	name := strings.Map(func(r rune) rune {
		switch {
		case 'a' <= r && r <= 'z':
			return r
		case 'A' <= r && r <= 'Z':
			return r + ('a' - 'A')
		}
		return -1
	}, s)
	switch name {
	case "auth", "xauth", "sid", "sig", "key":
		return true
	}
	for _, part := range [...]string{
		"token", "cookie", "secret", "authorization", "password", "passwd",
		"credential", "privatekey", "apikey", "accesskey", "signature", "bearer",
		"sessionid", "clientkey", "passphrase", "authkey", "connectionstring",
		"debuggerurl", "browserwsurl", "secwebsocketprotocol", "ticket",
	} {
		if strings.Contains(name, part) {
			return true
		}
	}
	return false
}

func scrub(value any, depth int) any {
	if depth > 64 {
		return redacted
	}
	switch v := value.(type) {
	case map[string]any:
		for k, x := range v {
			if strings.EqualFold(k, "name") || strings.EqualFold(k, "key") || strings.EqualFold(k, "header") {
				if name, ok := x.(string); ok && sensitiveName(name) {
					return redacted
				}
			}
		}
		for k, x := range v {
			if Redact(k) == redacted {
				delete(v, k)
				continue
			}
			if sensitiveName(k) {
				v[k] = redacted
			} else {
				v[k] = scrub(x, depth+1)
			}
		}
	case []any:
		if len(v) == 2 {
			if name, ok := v[0].(string); ok && sensitiveName(name) {
				return redacted
			}
		}
		for i, x := range v {
			v[i] = scrub(x, depth+1)
		}
	case string:
		return Redact(v)
	}
	return value
}
