package conformance

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"

	"voodoo/internal/graph"
	host "voodoo/internal/vdp"
)

func request(id, method, params string) string {
	return frame(`{"params":` + params + `,"method":"` + method + `","\u0069d":` + id + `,"jsonrpc":"2.0"}`)
}

func response(t *testing.T, r io.Reader, id string, code int) host.Frame {
	t.Helper()
	f := readReply(t, r)
	checkReply(t, f, id, code)
	return f
}

func readReply(t *testing.T, r io.Reader) host.Frame {
	t.Helper()
	f, err := host.ReadFrame(r)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func checkReply(t *testing.T, f host.Frame, id string, code int) {
	t.Helper()
	if string(f.ID) != id || (f.Error == nil) != (code == 0) || f.Error != nil && f.Error.Code != code {
		t.Fatalf("want ID %s code %d, got ID %s error %v", id, code, f.ID, f.Error)
	}
}

func checkBounds(t *testing.T, cmd []string) {
	// Exact encoded limits count UTF-8 bytes and include the quotes around string IDs.
	id := `"` + strings.Repeat(`\u0061`, 21) + `"`
	method := strings.Repeat("界", 42) + "ab"
	wire := request(id, method, `{"id":"inner","text":"🕯"}`)
	wire = frame(wire[4:] + strings.Repeat(" ", host.MaxFrameBytes+4-len(wire)))
	out := runSDK(t, cmd, strings.NewReader(hello+wire), true)
	response(t, out, "1", 0)
	response(t, out, id, -32601)
	if out.Len() != 0 {
		t.Fatal("data after EOF")
	}
	// Keep the write end open to distinguish immediate length rejection from
	// a driver waiting for the body and failing only when the input ends.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err = w.Write([]byte{1, 0, 16, 0}); err != nil {
		t.Fatal(err)
	}
	if runSDK(t, cmd, r, false).Len() != 0 {
		t.Fatal("oversized request produced output")
	}
	for name, bad := range map[string]string{
		"partial header": "\x01\x00\x00",
		"missing body":   query[:4],
		"partial body":   query[:len(query)-1],
		"overflow":       "\xff\xff\xff\xff",
		"range":          request("-9223372036854775809", "graph.query", "{}"),
		"long ID":        request(`"x`+id[1:], "graph.query", "{}"),
		"long method":    request("2", method+"a", "{}"),
		"padded method":  request("2", "\u0085query", "{}"),
		"surrogate":      request(`"\udc00"`, "graph.query", "{}"),
		"bad escape":     request("2", "graph.query", `{"note":"\uD800"}`),
		"bad JSON":       request("2", "graph.query", `{"a":[true,]}`),
		"duplicate":      request("2", "state.write", `{"value":true,"v\u0061lue":false}`),
		"unknown":        frame(query[4:len(query)-1] + `,"extra":null}`),
		"array":          request("2", "graph.query", "[]"),
	} {
		t.Run(name, func(t *testing.T) {
			out := runSDK(t, cmd, strings.NewReader(hello+bad), false)
			response(t, out, "1", 0)
			if out.Len() != 0 {
				t.Fatal("malformed request produced output")
			}
		})
	}
}

func checkPipeline(t *testing.T, cmd []string) {
	const ref = `{"node":"lamp","name":"power"}`
	const write = `{"cell":` + ref + `,"value":true`
	// Queue all requests without waiting for replies. Failed calls must not
	// close the stream or change the revision observed by the final read.
	cases := []struct {
		id, method, params string
		code               int
	}{
		{"-9223372036854775808", "灯", "{}", -32601},
		{"120", "state.write", write + `,"expected":null}`, -32602},
		{"121", "state.write", write + `,"expected":false}`, -32602},
		{"122", "state.write", write + `,"expected":-0}`, -32602},
		{"123", "state.write", write + `,"expected":18446744073709551616}`, -32602},
		{"124", "state.write", write + `,"expected":"0"}`, -32602},
		{"125", "state.write", write + `,"expected":0e0}`, -32602},
		{"126", "state.write", write + `,"expected":0.0000000001}`, -32602},
		{`"💡"`, "state.write", write + `,"expected":0.0}`, -32602},
		{"-0", "state.read", `{"node":"lamp","name":"power","extra":1}`, -32602},
		{"87", "vdp.close", `{"extra":true}`, -32602},
		{"32", "state.write", write + `,"extra":1}`, -32602},
		{"31", "state.write", `{"cell":{"name":"power","node":"lamp","x":1},"value":true}`, -32602},
		{`"x\u2600"`, "state.write", write + `,"expected":0}`, 0},
		{"5", "rollback", `{"undoId":"missing"}`, -32602},
		{"4", "state.write", write + `,"expected":0}`, -32602},
		{`"4"`, "state.subscribe", `{"id":"events","filter":{"selector":{}}}`, -32601},
	}
	var input strings.Builder
	input.WriteString(hello)
	for _, c := range cases {
		input.WriteString(request(c.id, c.method, c.params))
	}
	input.WriteString(request(`""`, "state.read", ref))
	out := runSDK(t, cmd, strings.NewReader(input.String()), true)
	response(t, out, "1", 0)
	for _, c := range cases {
		response(t, out, c.id, c.code)
	}
	checkState(t, out, 1)
}

func checkState(t *testing.T, out *bytes.Buffer, revision uint64) {
	t.Helper()
	f := response(t, out, `""`, 0)
	var state graph.StateCell
	if json.Unmarshal(f.Result, &state) != nil || string(state.Value) != "true" || state.Revision != revision || out.Len() != 0 {
		t.Fatalf("unexpected final state %s or %d trailing bytes", f.Result, out.Len())
	}
}

func checkReceipts(t *testing.T, cmd []string) {
	const mutation = `{"cell":{"node":"lamp","name":"power"},"value":true}`
	var input strings.Builder
	input.WriteString(hello)
	for i := 2; i <= 4098; i++ {
		input.WriteString(request(strconv.Itoa(i), "state.write", mutation))
	}
	input.WriteString(request(`""`, "state.read", `{"node":"lamp","name":"power"}`))
	out := runSDK(t, cmd, strings.NewReader(input.String()), true)
	response(t, out, "1", 0)
	seen := make(map[string]bool)
	for i := 2; i <= 4097; i++ {
		f := response(t, out, strconv.Itoa(i), 0)
		var effect graph.Effect
		if json.Unmarshal(f.Result, &effect) != nil || effect.UndoID == "" || seen[effect.UndoID] {
			t.Fatalf("bad receipt for request %d: %s", i, f.Result)
		}
		seen[effect.UndoID] = true
	}
	response(t, out, "4098", -32000)
	checkState(t, out, 4096)
}

// Each probe checks exactly one cleanup and makes graph.query return an
// unserializable value. Neither a failed reply nor EOF may leave stray bytes.
func checkCallbacks(t *testing.T, cmd []string) {
	sub := request("3", "state.subscribe", `{"id":"watch","filter":{"selector":{}}}`)
	for _, end := range []string{"", closeFrame, query} {
		out := runSDK(t, cmd, strings.NewReader(hello+sub+end), true)
		response(t, out, "1", 0)
		f, err := host.ReadFrame(out)
		var e host.Event
		if err != nil || f.Method != host.MethodEvent || len(f.ID) != 0 || json.Unmarshal(f.Params, &e) != nil ||
			e.Subscription != "watch" || e.Event.Sequence != 1 || e.Event.Topic != "sample" {
			t.Fatal("bad notification", f, err)
		}
		response(t, out, "3", 0)
		if end == closeFrame {
			response(t, out, "2", 0)
		}
		if out.Len() != 0 {
			t.Fatalf("unexpected reply bytes: %q", out)
		}
	}
}

func checkConcurrent(t *testing.T, d *host.Client) {
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 24 {
		wg.Go(func() {
			<-start
			ref := graph.CellRef{Node: "lamp", Name: "power"}
			if i%2 == 0 {
				ref.Name = "missing"
			}
			got, err := d.Read(t.Context(), ref)
			if i%2 == 0 {
				var rpc *host.RPCError
				if !errors.As(err, &rpc) || rpc.Code != -32602 {
					t.Errorf("invalid read %d: %v", i, err)
				}
			} else if err != nil || got.Name != ref.Name || string(got.Value) != "false" {
				t.Errorf("valid read %d: %+v %v", i, got, err)
			}
		})
	}
	close(start)
	wg.Wait()
}
