package sandbox

import (
	"bytes"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
)

const redacted = "[redacted]"

var (
	fieldSecret = regexp.MustCompile("(?i)(token|cookie|secret|authorization|password|passwd|credential|privatekey|apikey|accesskey|signature|bearer|sessionid|clientkey|passphrase|authkey|connectionstring|debuggerurl|browserwsurl|secwebsocketprotocol|ticket|^x?auth$|^sid$|^sig$|^key$)")
	textSecret  = regexp.MustCompile("(?i)v1\\.[a-z0-9_-]{43}|(?:voodoo\\.v1,|sec-websocket-protocol:)|(?:bearer|basic|digest)\\s+[^\\s]+|(?:token|cookie|secret|auth(?:orization)?|pass(?:word|wd|phrase)|credential|private[-_ ]?key|api[-_ ]?key|access[-_ ]?key|signature|ticket|session[-_ ]?id|[?&](?:key|sid|sig|code)|/devtools/(?:browser|page))\\W{1,8}\\S|://[^/\\s]*@|[a-f0-9]{32,}|eyJ[A-Za-z0-9_-]+\\.[A-Za-z0-9_-]+\\.|-----BEGIN [A-Z ]*PRIVATE KEY-----")
)

func plainSafe(s string) bool {
	for i := range len(s) {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}

func Redact(s string) string {
	if len(s) < 32 && plainSafe(s) {
		return s
	}
	if textSecret.MatchString(s) {
		return redacted
	}
	return s
}

func Doctor(value any) ([]byte, error) {
	raw, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	if len(raw) > 8<<20 {
		return nil, errors.New("diagnostics exceed 8 MiB")
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var doc any
	if err := dec.Decode(&doc); err != nil {
		return nil, err
	}
	return json.MarshalIndent(scrub(doc, 0), "", "  ")
}

func sensitiveName(s string) bool {
	return fieldSecret.MatchString(strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			return r
		}
		return -1
	}, s))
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
