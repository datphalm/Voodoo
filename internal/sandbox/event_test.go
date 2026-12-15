package sandbox

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactJSON(t *testing.T) {
	for _, input := range []string{
		" \r\n null\t ",
		` {"id":9007199254740993,"headers":[["Authorization","opaque"]],"nested":{"api-key":"opaque"}} `,
		`{"payload":"<tag>&","secret":"opaque","name":"消息","n":1.2e-10}`,
		`[{"name":"X-Api-Key","value":"opaque"}, "Bearer opaque"]`,
		strings.Repeat("[", 65) + `"opaque"` + strings.Repeat("]", 65),
	} {
		raw := json.RawMessage(input)
		pretty, err := Doctor(raw)
		if err != nil {
			t.Fatal(err)
		}
		var expected bytes.Buffer
		if err := json.Compact(&expected, pretty); err != nil {
			t.Fatal(err)
		}
		got, err := RedactJSON(raw)
		if err != nil || !bytes.Equal(got, expected.Bytes()) || bytes.Contains(got, []byte("opaque")) {
			t.Fatal("compact event and diagnostic projections differ or are unsafe", err)
		}
		if strings.Contains(input, "9007199254740993") && !bytes.Contains(got, []byte("9007199254740993")) {
			t.Fatal("large integer rounded")
		}
		clear(got)
		if string(raw) != input {
			t.Fatal("input was overwritten")
		}
	}
	for _, raw := range []json.RawMessage{
		nil, []byte("true false"), []byte("1\u00a0"), []byte("null\x00"), []byte(`{"x":1`),
		[]byte{'"', 0xff, '"'}, bytes.Repeat([]byte("1"), (8<<20)+1),
	} {
		if got, err := RedactJSON(raw); err == nil || got != nil {
			t.Fatalf("accepted malformed or oversized event of length %d", len(raw))
		}
	}
}
