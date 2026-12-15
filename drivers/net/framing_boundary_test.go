package main

import (
	"bytes"
	"errors"
	"testing"
)

func TestStrictMessageBoundary(t *testing.T) {
	// Supply well-framed but invalid bodies, bypassing the request builder's
	// own JSON checks so the receive-side policy must reject each case.
	for _, body := range []string{
		`{"x":1,"\u0078":2}`, `{"nested":{"x":1,"x":2}}`, `{"x":"\ud800"}`,
		"{\"x\":\"\xff\"}", `[]`, `{}{}`, "{}\x00",
	} {
		head := []byte("POST /echo HTTP/1.1\r\nHost: 127.0.0.1:8080\r\nContent-Type: application/json\r\nTransfer-Encoding: chunked\r\n\r\n")
		for p, wire := range map[string][]byte{
			"chunked":              appendChunks(head, []byte(body)),
			"ws-fragmented":        clientFrames([]byte(body), 1, [][4]byte{{1}, {2}}),
			"ws-binary-fragmented": clientFrames([]byte(body), 2, [][4]byte{{3}, {4}}),
		} {
			old := bytes.Clone(wire)
			out, changed, err := transformRequest(p, wire, nil)
			if !errors.Is(err, errJSONBody) || changed || out != nil || !bytes.Equal(old, wire) {
				t.Errorf("%s accepted or altered malformed JSON %q: %v", p, body, err)
			}
		}
	}
}

func TestH2FrameBoundary(t *testing.T) {
	headers := []byte{0, 0, 1, 1, 4, 0, 0, 0, 1, 0x83}
	data := []byte{0, 0, 2, 0, 1, 0, 0, 0, 1, '{', '}'}
	open := bytes.Clone(headers)
	open[4] = 0
	other := bytes.Clone(data)
	other[8] = 3
	var valid h2Direction
	if err := valid.feed(bytes.Join([][]byte{headers, data}, nil)); err != nil || !valid.msg.end ||
		valid.msg.id != 1 || len(valid.pending) != 0 || string(valid.msg.data) != "{}" {
		t.Fatal("valid HTTP/2 control sample failed")
	}
	for name, wire := range map[string][]byte{
		"oversize":            {0, 64, 1, 1, 4, 0, 0, 0, 1},
		"even-stream":         {0, 0, 1, 1, 4, 0, 0, 0, 2, 0x83},
		"reserved-stream-bit": {0, 0, 1, 1, 4, 0x80, 0, 0, 1, 0x83},
		"stray-continuation":  {0, 0, 1, 9, 4, 0, 0, 0, 1, 0x83},
		"data-first":          data,
		"unclosed-headers":    bytes.Join([][]byte{open, data}, nil),
		"changed-stream":      bytes.Join([][]byte{headers, other}, nil),
		"after-end":           bytes.Join([][]byte{headers, data, data}, nil),
	} {
		var d h2Direction
		var err error
		for i := range wire {
			if err = d.feed(wire[i : i+1]); err != nil {
				break
			}
		}
		if !errors.Is(err, errH2Frame) {
			t.Errorf("%s expected a framing error, got %v", name, err)
		}
	}
}
