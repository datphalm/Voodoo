package relay

import (
	"bytes"
	"encoding/json"
	"testing"
	"unicode/utf8"
)

func FuzzRelayFrame(f *testing.F) {
	f.Add([]byte(`{"type":"welcome","room":"ABC123","peerId":"self","peers":["a","b"]}`))
	f.Add([]byte(`{"type":"join","room":"ABC123","peerId":"a"}`))
	f.Add([]byte(`{"type":"leave","room":"ABC123","peerId":"self"}`))
	f.Add([]byte(`{"type":"msg","room":"ABC123","from":"a","to":"self","event":"cursor","data":{"x":"雪"}}`))
	f.Add([]byte(`{"type":"msg","room":"ABC123","from":"a","data":null}`))
	f.Add([]byte(`{"type":"msg","room":"OTHER1","from":"a","data":false}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		const room = "ABC123"
		// Empty ID is the handshake phase. A welcome must never be
		// interpreted as a post-admission event, or vice versa.
		for _, id := range []string{"", "self"} {
			frame, err := decodeFrame(data, room, id)
			if err != nil {
				continue
			}
			if frame.Room != room || (frame.Type == "welcome") != (id == "") || len(data) > MaxFrameBytes || !utf8.Valid(data) {
				t.Fatal("invalid phase, room or encoding accepted")
			}
			if frame.Type == "msg" && (frame.From == id || frame.To != "" && frame.To != id || !json.Valid(frame.Data)) {
				t.Fatal("invalid sender, recipient or payload")
			}
			encoded, err := json.Marshal(frame)
			if err != nil {
				t.Fatal(err)
			}
			// Escaping strings can expand a frame past the wire cap.
			if len(encoded) > MaxFrameBytes {
				continue
			}
			got, err := decodeFrame(encoded, room, id)
			if err != nil {
				t.Fatalf("rejected re-encoded frame: %v", err)
			}
			again, err := json.Marshal(got)
			if err != nil || !bytes.Equal(encoded, again) {
				t.Fatalf("unstable relay frame: %v", err)
			}
		}
	})
}
