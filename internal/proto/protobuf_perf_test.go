package proto

import (
	"bytes"
	"testing"
)

func TestProtobufLengthDelimitedFields(t *testing.T) {
	raw := mustHex(t, "0a00 12017a 1a020801 2201ff 2a02ff00")
	doc := roundTrip(t, "protobuf", "identity", raw)
	for i, want := range []string{"string", "string", "message", "bytes", "bytes"} {
		if doc.Root.Children[i].Kind != want {
			t.Fatalf("field %d got %s want %s", i, doc.Root.Children[i].Kind, want)
		}
	}

	// A printable field only needs its string representation.
	batch := bytes.Repeat([]byte{10, 3, 'a', 'b', 'c'}, 32)
	n := testing.AllocsPerRun(50, func() {
		d, err := Decode("protobuf", "identity", batch)
		if err != nil || len(d.Root.Children) != 32 {
			t.Fatalf("invalid batch: %v", err)
		}
	})
	if n > 80 {
		t.Fatalf("32 printable fields allocated %.0f times", n)
	}
}
