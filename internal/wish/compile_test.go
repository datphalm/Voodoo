package wish_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"voodoo/internal/drivers/fsclip"
	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/sidecar"
	"voodoo/internal/wish"
)

func TestBusWish(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	sc, err := sidecar.StartServer(sidecar.Config{DataDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer sc.Close()
	info := sc.Info()
	headers := http.Header{"Authorization": {"Bearer " + info.Token}}
	conn, _, err := websocket.Dial(ctx, info.WSURL+"/ws/bus", &websocket.DialOptions{HTTPHeader: headers})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err = conn.Write(ctx, websocket.MessageText, []byte(`{"type":"subscribe","topic":"wish.done"}`)); err != nil {
		t.Fatal(err)
	}
	for sc.Status().BusTopics == 0 {
		select {
		case <-ctx.Done():
			t.Fatal("bus never subscribed")
		case <-time.After(time.Millisecond):
		}
	}
	spec := wish.Spec{ID: "bus-test", Target: "test", Action: "bus.publish", Topic: "wish.done", Value: []byte(`{"z":"café","a":9007199254740993}`)}
	bundle, err := wish.Compile(ctx, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	spec.Value = []byte(`{"a": 9007199254740993, "z":"café"}`)
	b, err := wish.Compile(ctx, spec, nil)
	if err != nil || !bytes.Equal(b.Manifest, bundle.Manifest) {
		t.Fatal("non-deterministic manifest", err)
	}
	if bytes.Contains(bundle.Manifest, []byte(info.Token)) {
		t.Fatal("session token in artifact")
	}
	parsed, err := modpkg.ParseManifest(bundle.Manifest)
	if err != nil || parsed.Mod.Schema != 3 || len(parsed.Mod.Capabilities) != 1 || parsed.Mod.Capabilities[0] != "bus" {
		t.Fatal(err)
	}
	publish := func(ctx context.Context, topic string, data json.RawMessage) error {
		payload, err := json.Marshal(map[string]any{"topic": topic, "data": data})
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, "POST", info.URL+"/api/bus", bytes.NewReader(payload))
		if err != nil {
			return err
		}
		req.Header = headers.Clone()
		req.Header.Set("Content-Type", "application/json")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		defer res.Body.Close()
		_, err = io.Copy(io.Discard, res.Body)
		if res.StatusCode != 200 {
			return errors.New(res.Status)
		}
		return err
	}
	mutated := bytes.Replace(bundle.Manifest, []byte(`trigger = "apply"`), []byte(`trigger = "bus.publish"`), 1)
	if err := wish.Verify(ctx, mutated, nil, publish); err == nil {
		t.Fatal("unverified manifest was executed")
	}
	if err := wish.Verify(ctx, bundle.Manifest, nil, publish); err != nil {
		t.Fatal(err)
	}
	_, event, err := conn.Read(ctx)
	if err != nil || !bytes.Contains(event, []byte(`"topic":"wish.done"`)) || !bytes.Contains(event, []byte(`"data":{"a":9007199254740993,"z":"café"}`)) {
		t.Fatalf("event %q, %v", event, err)
	}
}

func TestSnapshot(t *testing.T) {
	n := graph.Node{ID: "p/1", Name: "Credential secret excluded", Attributes: graph.AttributeMap{"cookie": []byte(`"session-secret"`)}, Cells: []graph.StateCell{{Name: "title", Value: []byte(`"before"`), Writable: true}}}
	spec := wish.Spec{ID: "rename", Target: "editor", Action: "graph.write", Name: "title", Value: []byte(`"after"`), Expect: []byte(`"before"`), Snapshot: []graph.Node{n, {ID: "p/2"}}, Diff: &graph.GraphDiff{Removed: []graph.NodeID{"p/2"}}}
	b, err := wish.Compile(t.Context(), spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b.Manifest), "secret") || strings.Contains(string(b.Manifest), "before") {
		t.Fatal("snapshot data exported")
	}
	m, err := modpkg.ParseManifest(b.Manifest)
	if err != nil || m.Rules[0].Args != `{"node":"p/1","name":"title","value":"after"}` {
		t.Fatalf("compiled args: %s (%v)", b.Manifest, err)
	}
	spec.Expect = []byte(`"stale"`)
	if _, err = wish.Compile(t.Context(), spec, nil); err == nil {
		t.Fatal("stale precondition accepted")
	}
	spec.Expect = nil
	spec.Diff = nil
	if _, err = wish.Compile(t.Context(), spec, nil); err == nil {
		t.Fatal("ambiguous snapshot accepted")
	}
	spec.Snapshot = spec.Snapshot[:1]
	spec.Snapshot[0].Cells[0].Writable = false
	if _, err = wish.Compile(t.Context(), spec, nil); err == nil {
		t.Fatal("read-only cell accepted")
	}
}

func TestInvalidPayload(t *testing.T) {
	for _, raw := range []string{`{"nested":[{"access_token":"secret"}]}`, `{"API-KEY":"abc"}`, `"Bearer secret"`, `{}[]`, `[1,,2]`, strings.Repeat("[", 100) + "0" + strings.Repeat("]", 100), strings.Repeat("x", 70000)} {
		spec := wish.Spec{ID: "test", Target: "app", Action: "bus.publish", Topic: "wish", Value: []byte(raw)}
		if _, err := wish.Compile(t.Context(), spec, nil); err == nil {
			t.Error("invalid payload accepted")
		}
	}
}

func TestWishSelectionAndMutationGuards(t *testing.T) {
	ctx := t.Context()
	n := graph.Node{ID: "p/1", Role: "button", Actions: []graph.ActionSpec{{Name: "apply", Reversible: true}}}
	spec := wish.Spec{ID: "select", Target: "editor", Action: "graph.invoke", Selector: "button", Name: "apply", Args: []byte(`{"delta":1}`), Snapshot: []graph.Node{{ID: "p/2", Role: "label"}}, Diff: &graph.GraphDiff{Added: []graph.Node{{ID: n.ID, Role: "other"}}, Updated: []graph.Node{n}}}
	b, err := wish.Compile(ctx, spec, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = b.Write(""); err == nil {
		t.Fatal("accepted empty destination")
	}
	if err = wish.Verify(ctx, b.Manifest, nil, nil); err == nil {
		t.Fatal("verified without a live provider")
	}
	if err = wish.Verify(ctx, []byte("invalid"), nil, nil); err == nil {
		t.Fatal("invalid manifest")
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err = wish.Compile(canceled, spec, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, change := range []func(*wish.Spec){
		func(s *wish.Spec) { s.ID = "" }, func(s *wish.Spec) { s.Name = "unsupported" }, func(s *wish.Spec) { s.Target = "key\x00" },
		func(s *wish.Spec) { s.ID = "authorization: secret" }, func(s *wish.Spec) { s.Selector = "[" }, func(s *wish.Spec) { s.Selector = "missing" },
		func(s *wish.Spec) { s.Action = "unknown" }, func(s *wish.Spec) { s.Action = "graph.write" }, func(s *wish.Spec) { s.Action = "bus.publish" },
		func(s *wish.Spec) { s.Topic = "also" }, func(s *wish.Spec) { s.Snapshot = []graph.Node{n, n} },
		func(s *wish.Spec) {
			s.Selector = ""
			s.Diff = nil
			s.Snapshot = []graph.Node{{ID: "token=x", Actions: n.Actions}}
		},
		func(s *wish.Spec) {
			s.Diff = nil
			s.Snapshot = []graph.Node{{ID: n.ID, Actions: []graph.ActionSpec{{Name: s.Name}}}}
		},
	} {
		bad := spec
		change(&bad)
		if _, err := wish.Compile(ctx, bad, nil); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestLiveFileWishRestoresAndRefusesDrift(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	path := filepath.Join(dir, "note")
	if err := os.WriteFile(path, []byte("before"), 0600); err != nil {
		t.Fatal(err)
	}
	d, err := fsclip.New(dir, false, true)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	spec := wish.Spec{ID: "edit", Target: "file", Selector: "file", Action: "graph.write", Name: "text", Value: []byte(`"after"`)}
	b, err := wish.Compile(ctx, spec, d)
	if err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := b.Write(out); err != nil {
		t.Fatal(err)
	}
	if b.Write(out) == nil || b.Write(path) == nil {
		t.Fatal("overwrote an existing artifact")
	}
	if err := wish.Verify(ctx, b.Manifest, d, nil); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "before" {
		t.Fatal(string(got), err)
	}
	spec.Snapshot = []graph.Node{{ID: "untrusted"}}
	if _, err := wish.Compile(ctx, spec, d); err == nil {
		t.Fatal("mixed live and snapshot")
	}
	spec.Snapshot = nil
	for _, sel := range []string{"", "[", "absent"} {
		spec.Selector = sel
		if _, err := wish.Compile(ctx, spec, d); err == nil {
			t.Fatal(sel)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "other"), []byte("unrelated"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := wish.Verify(ctx, b.Manifest, d, nil); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatal(err)
	}
	if err := d.Close(); err != nil {
		t.Fatal(err)
	}
	if err := wish.Verify(ctx, b.Manifest, d, nil); err == nil {
		t.Fatal("verified against closed provider")
	}
}
