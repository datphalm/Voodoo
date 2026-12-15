package sandbox

import (
	"strings"
	"testing"
)

func BenchmarkRedact(b *testing.B) {
	for _, tc := range []struct{ name, text string }{
		{"Short", "visible_124"},
		{"Status", "request went through"},
		{"LongWord", strings.Repeat("q", 40000)},
		{"HiddenHex", strings.Repeat("z", 39968) + strings.Repeat("Af05", 8)},
		{"Structured", "net.trace"},
	} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(tc.text)))
			for b.Loop() {
				Redact(tc.text)
			}
		})
	}
}
