package cdp

import (
	"bytes"
	"fmt"
	"strings"
	"testing"

	"voodoo/internal/runtime"
)

func TestBinaryFetchRules(t *testing.T) {
	const prefix = `{"url":"http://127.0.0.1:*/owned"`
	meta := runtime.ModMeta{Schema: 3, Capabilities: []string{"net:127.0.0.1"}}
	base := runtime.Rule{Name: "later", Trigger: "apply"}
	wasm := []byte{0, 97, 115, 109, 1, 0, 0, 0, 5, 3, 1, 0, 1}
	for _, tc := range []struct {
		action, fields string
		input, want    []byte
	}{
		{"wasm.inspect", "", wasm, nil},
		{"wasm.rewrite", `,"options":{"exportMemory":true,"memoryName":"watch"}`, wasm, []byte("watch")},
		{"proto.inspect", `,"format":"msgpack"`, []byte{0x91, 0x01}, nil},
		{"proto.edit", `,"format":"protobuf","path":"1","value":4`, []byte{8, 3}, []byte{8, 4}},
		{"proto.edit", `,"format":"protobuf","path":"1","value":3`, []byte{8, 3}, nil},
	} {
		m := runtime.Manifest{Mod: meta, Rules: []runtime.Rule{base, {Name: "owned", Trigger: "fetch.response", Action: tc.action, Args: prefix + tc.fields + "}"}}}
		observed := 0
		rules, err := BinaryRules(&m, func(format string, raw []byte) {
			if !bytes.Equal(raw, tc.input) || !strings.HasPrefix(tc.action, "wasm") && !strings.Contains(tc.fields, format) {
				t.Fatal("invalid observation", format, raw)
			}
			observed++
		})
		if err != nil || len(rules) != 1 || len(m.Rules) != 1 || m.Rules[0] != base {
			t.Fatal(tc.action, rules, err)
		}
		got, err := rules[0].transform(tc.input)
		if err != nil || observed != 1 || (tc.want == nil && got != nil) || !bytes.Contains(got, tc.want) {
			t.Fatalf("%s: %x %v", tc.action, got, err)
		}
		if _, err = rules[0].transform([]byte{0xc1}); err == nil || observed != 1 {
			t.Fatal("observed malformed wire data", tc.action)
		}
	}
	for i, pair := range [][2]string{
		{"wasm.inspect", "{"}, {"wasm.inspect", prefix + `,"bogus":1}`}, {"wasm.inspect", `{"url":"https://ungranted.invalid/a"}`},
		{"wasm.inspect", prefix + `,"resourceType":"unknown"}`}, {"wasm.rewrite", prefix + "}"}, {"proto.edit", prefix + `,"format":"protobuf","path":"1"}`},
		{"unsupported", prefix + "}"},
	} {
		r := runtime.Rule{Name: fmt.Sprint(i), Trigger: "fetch.response", Action: pair[0], Args: pair[1]}
		m := runtime.Manifest{Mod: meta, Rules: []runtime.Rule{r, base}}
		if _, err := BinaryRules(&m, nil); err == nil || len(m.Rules) != 2 || m.Rules[0] != r {
			t.Fatal("accepted or partially consumed", pair)
		}
	}
	if _, err := BinaryRules(&runtime.Manifest{Mod: runtime.ModMeta{Schema: 3, Capabilities: []string{"bad:"}}}, nil); err == nil {
		t.Fatal("unknown capability")
	}
}
