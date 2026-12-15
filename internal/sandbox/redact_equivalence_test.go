package sandbox

import (
	"regexp"
	"strings"
	"testing"
)

func checkReferenceRedaction(t *testing.T, s string) {
	t.Helper()
	want := s
	if textSecret.MatchString(s) {
		want = redacted
	}
	if Redact(s) != want {
		t.Fatalf("redactor disagrees with the reference regexp for a %d byte input", len(s))
	}
}

func TestRedactWordBoundaries(t *testing.T) {
	for _, prefix := range []string{"", "prefix", "_", strings.Repeat("q", 129)} {
		for _, n := range []int{30, 31, 32, 33, 128} {
			digits := strings.Repeat("A9bc", 32)[:n]
			checkReferenceRedaction(t, prefix+digits+"tail")
			checkReferenceRedaction(t, prefix+digits+"_f")
		}
	}
	// Changing a single byte can join two hexadecimal runs or introduce a
	// delimiter. Check every byte, including invalid UTF-8 and ASCII controls.
	for i := range 256 {
		value := string([]byte{byte(i)})
		checkReferenceRedaction(t, "q"+strings.Repeat("f", 16)+value+strings.Repeat("0", 15)+"q")
		checkReferenceRedaction(t, "auth"+value+"a")
	}
}

func FuzzRedact(f *testing.F) {
	for _, s := range []string{"", "q_auth_key", "auth=a", "api_key=x", "bearer x", "ſecret=X", "v1." + strings.Repeat("Z", 43), "hello" + strings.Repeat("Af01", 8) + "q", "https://user:pwd@127.0.0.1"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		if len(s) <= 65536 {
			checkReferenceRedaction(t, s)
			checkFieldPolicy(t, s)
		}
	})
}

// Preserve the original policy as an independent oracle for the optimized matcher.
var originalFieldPolicy = regexp.MustCompile("(?i)(token|cookie|secret|authorization|password|passwd|credential|privatekey|apikey|accesskey|signature|bearer|sessionid|clientkey|passphrase|authkey|connectionstring|debuggerurl|browserwsurl|secwebsocketprotocol|ticket|^x?auth$|^sid$|^sig$|^key$)")

func checkFieldPolicy(t *testing.T, name string) {
	t.Helper()
	letters := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z' {
			return r
		}
		return -1
	}, name)
	if sensitiveName(name) != originalFieldPolicy.MatchString(letters) {
		t.Fatalf("field redaction changed for a name of length %d", len(name))
	}
}

func TestRedactFieldNames(t *testing.T) {
	for _, name := range strings.Split("token cookie secret authorization password passwd credential privatekey apikey accesskey signature bearer sessionid clientkey passphrase authkey connectionstring debuggerurl browserwsurl secwebsocketprotocol ticket auth xauth sid sig key id monkey payload", " ") {
		for _, changed := range []string{name, "X-" + name, name + "Suffix", strings.ToUpper(name), strings.Join(strings.Split(name, ""), "_2-")} {
			checkFieldPolicy(t, changed)
		}
	}
}
