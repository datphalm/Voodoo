package vdp

import (
	"bytes"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func TestFrameBufferOwnership(t *testing.T) {
	for i := range 8 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			id := json.RawMessage(fmt.Sprint(i))
			var wire bytes.Buffer
			var got, want []Frame
			for _, size := range []int{0, 16, smallFrame - 64, smallFrame, 2 * smallFrame, 8} {
				raw := json.RawMessage(`{"name":"` + strings.Repeat(string(rune('a'+i)), size) + `"}`)
				for _, f := range []Frame{
					{JSONRPC: "2.0", ID: id, Method: MethodRead, Params: raw},
					{JSONRPC: "2.0", ID: id, Result: raw},
					{JSONRPC: "2.0", ID: id, Error: &RPCError{Code: -32602, Message: "invalid", Data: raw}},
				} {
					if err := WriteFrame(&wire, f); err != nil {
						t.Fatal(err)
					}
					value, err := ReadFrame(&wire)
					if err != nil {
						t.Fatal(err)
					}
					want = append(want, f)
					got = append(got, value)
				}
			}
			if !reflect.DeepEqual(want, got) {
				t.Fatal("retained frame changed after later reads or writes")
			}
		})
	}
}
