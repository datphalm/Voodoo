package vdp

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
)

func wire(body string) string {
	return string(binary.LittleEndian.AppendUint32(nil, uint32(len(body)))) + body
}

func credentials(t *testing.T) string {
	t.Helper()
	t.Setenv("VOODOO_VDP_SESSION", "test")
	t.Setenv("VOODOO_VDP_TOKEN", "0123456789abcdef")
	return wire(`{"jsonrpc":"2.0","id":1,"method":"vdp.hello","params":{"version":1,"session":"test","token":"0123456789abcdef"}}`)
}

func replies(t *testing.T, b *bytes.Buffer) []map[string]json.RawMessage {
	t.Helper()
	var out []map[string]json.RawMessage
	for b.Len() > 0 {
		var n uint32
		if err := binary.Read(b, binary.LittleEndian, &n); err != nil || n > MaxFrame || n > uint32(b.Len()) {
			t.Fatal(n, err)
		}
		var msg map[string]json.RawMessage
		if err := json.Unmarshal(b.Next(int(n)), &msg); err != nil || string(msg["jsonrpc"]) != `"2.0"` {
			t.Fatal(msg, err)
		}
		out = append(out, msg)
	}
	return out
}

func TestServeRevisionAndCleanup(t *testing.T) {
	input := credentials(t)
	for i, value := range []string{"null", "-0", "true", "1.0", "1e0", "18446744073709551616", "18446744073709551615", "0"} {
		input += wire(fmt.Sprintf(`{"jsonrpc":"2.0","id":%d,"method":"state.write","params":{"expected":%s}}`, i+2, value))
	}
	input += wire(`{"jsonrpc":"2.0","id":"bye","method":"vdp.close","params":{}}`)
	var buf bytes.Buffer
	var revisions []any
	restored := 0
	err := Serve(iotest.OneByteReader(strings.NewReader(input)), &buf, "test", []string{"state.write"}, func(method string, p Object) (any, error) {
		revisions = append(revisions, p["expected"])
		return Object{"value": true}, nil
	}, func() error { restored++; return nil })
	if err != nil || restored != 1 || len(revisions) != 2 || revisions[0] != ^uint64(0) || revisions[1] != float64(0) {
		t.Fatal(revisions, restored, err)
	}
	got := replies(t, &buf)
	if len(got) != 10 || string(got[9]["result"]) != "{}" {
		t.Fatal(got)
	}
	for _, msg := range got[1:7] {
		var fault struct{ Code int }
		if json.Unmarshal(msg["error"], &fault) != nil || fault.Code != -32602 {
			t.Fatal(msg)
		}
	}
}

func TestServeSetupAndIdentity(t *testing.T) {
	hello := credentials(t)
	for _, session := range []string{"", "test\n", "test\r", "\xff", "a\x00b", strings.Repeat("界", 43)} {
		if validSession(session, "0123456789abcdef") {
			t.Errorf("accepted invalid session %q", session)
		}
	}
	handle := func(string, Object) (any, error) { t.Fatal("unexpected callback"); return nil, nil }
	restore := func() error { t.Fatal("unauthenticated cleanup"); return nil }
	for _, tc := range []struct {
		name    string
		methods []string
	}{
		{"", nil}, {"..", nil}, {"bad/id", nil}, {strings.Repeat("d", 129), nil},
		{"demo", []string{"m", "m"}}, {"demo", []string{" "}}, {"demo", []string{"m "}}, {"demo", []string{"state.subscribe"}}, {"demo", []string{"state.unsubscribe"}},
	} {
		if err := Serve(strings.NewReader(hello), io.Discard, tc.name, tc.methods, handle, restore); !errors.Is(err, Invalid) {
			t.Errorf("accepted %v: %v", tc, err)
		}
	}
	var out bytes.Buffer
	t.Setenv("VOODOO_VDP_SESSION", "elsewhere")
	if err := Serve(strings.NewReader(hello), &out, "test", nil, handle, restore); err == nil || strings.Contains(out.String(), "0123456789abcdef") {
		t.Fatal("authentication error")
	}
	frames := replies(t, &out)
	if len(frames) != 1 || !bytes.Contains(frames[0]["error"], []byte("-32001")) {
		t.Fatal(frames)
	}
}

func TestServeRestoreFailureAndEvents(t *testing.T) {
	hello := credentials(t)
	failure := errors.New("restore failed")
	for _, end := range []string{"", "\x01", wire(`{"jsonrpc":"2.0","id":3,"method":"vdp.close","params":{}}`)} {
		var out bytes.Buffer
		input := hello + wire(`{"jsonrpc":"2.0","id":"x","method":"graph.query","params":{}}`) + end
		count := 0
		err := Serve(strings.NewReader(input), &out, "demo", []string{"graph.query"}, func(string, Object) (any, error) {
			return []Object{}, Emit(&out, "watch", Object{"sequence": 1, "topic": "tick"})
		}, func() error { count++; return failure })
		if count != 1 || !errors.Is(err, failure) || end == "\x01" && !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Fatal(count, err)
		}
		frames := replies(t, &out)
		if len(frames) < 3 || string(frames[1]["method"]) != `"event.emit"` || frames[1]["id"] != nil || string(frames[2]["result"]) != "[]" {
			t.Fatal(frames)
		}
		if len(end) > 1 && (len(frames) != 4 || !bytes.Contains(frames[3]["error"], []byte("-32000"))) {
			t.Fatal("close did not report rollback failure")
		}
	}
	for _, id := range []string{"", strings.Repeat("灯", 43)} {
		if err := Emit(io.Discard, id, Object{}); !errors.Is(err, Invalid) {
			t.Fatal(err)
		}
	}
}

func TestJournalRetryKeepsPredecessors(t *testing.T) {
	var journal Journal
	var order string
	first, err := journal.Save(func() error { order += "A"; return nil })
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("busy")
	second, err := journal.Save(func() error {
		order += "B"
		if order == "B" {
			return failed
		}
		return nil
	})
	if err != nil || first == second {
		t.Fatal(first, second, err)
	}
	if err := journal.Restore(); !errors.Is(err, failed) || order != "B" {
		t.Fatal(order, err)
	}
	if _, err := journal.Rollback(first); !errors.Is(err, Invalid) {
		t.Fatal(err)
	}
	if err := journal.Restore(); err != nil || order != "BBA" {
		t.Fatal(order, err)
	}
	if _, err := journal.Rollback(second); !errors.Is(err, Invalid) {
		t.Fatal(err)
	}
}
