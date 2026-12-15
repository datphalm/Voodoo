package studio

import (
	"encoding/json"
	"strings"
	"testing"
)

func BenchmarkBusPreview(b *testing.B) {
	for _, tc := range []struct{ name, topic, data string }{
		{"Driver", "vm.watch", `{"sequence":12,"driver":"vm","event":"vm.watch","payload":"private"}`},
		{"Nested", "event", `{"headers":{"Authorization":"private"},"id":9007199254740993,"items":[1,2,3],"kind":"snapshot"}`},
		{"Long", "event", `"` + strings.Repeat("q", 40000) + `"`},
	} {
		b.Run(tc.name, func(b *testing.B) {
			raw := json.RawMessage(tc.data)
			b.ReportAllocs()
			for b.Loop() {
				if _, err := busPreview(tc.topic, raw); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
