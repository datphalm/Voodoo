package trace

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/wish"
)

func TestLockedTraceReplay(t *testing.T) {
	ctx := t.Context()
	rec := recorder(t, TraceFilter{})
	rec.Record(TraceEvent{Source: "bus", Topic: "ignored", Data: []byte("1")})
	id := rec.Record(TraceEvent{Source: "bus", Topic: "demo.ready", Data: []byte(`{"z":"café","count":9007199254740993}`)})
	raw, err := json.MarshalIndent(rec.Snapshot(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	var s TraceSession
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	bundle, err := Compile(ctx, s, "", "", 0)
	if err != nil {
		t.Fatal(err)
	}
	// A curated recording can place an earlier event at the end of hints.
	// Explicit selection must still reproduce the original action below.
	s.Hints[0], s.Hints[1] = s.Hints[1], s.Hints[0]
	last, err := Compile(ctx, s, "", "", 0)
	if err != nil || !bytes.Contains(last.Manifest, []byte("ignored")) {
		t.Fatalf("did not use final replay hint: %v", err)
	}
	dir := t.TempDir()
	if err := bundle.Write(dir); err != nil {
		t.Fatal(err)
	}
	loaded, err := modpkg.Load(ctx, dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Validate(false) == nil {
		t.Fatal("missing lock accepted")
	}
	if err := runtime.WriteLock(dir); err != nil {
		t.Fatal(err)
	}
	if err := loaded.Validate(false); err != nil {
		t.Fatal(err)
	}

	calls := 0
	publish := func(_ context.Context, topic string, data json.RawMessage) error {
		if topic != "demo.ready" || string(data) != `{"count":9007199254740993,"z":"café"}` {
			t.Fatalf("wrong replay: %s %s", topic, data)
		}
		calls++
		return nil
	}
	stack := runtime.New(ctx, runtime.Host{Publish: publish})
	defer stack.Close()
	for i := range 100 {
		again, err := Compile(ctx, s, "", "", id)
		if err != nil || !bytes.Equal(again.Manifest, bundle.Manifest) {
			t.Fatalf("compile %d: %v", i, err)
		}
		if err := wish.Verify(ctx, again.Manifest, nil, publish); err != nil {
			t.Fatal(err)
		}
		if err := stack.Install(ctx, loaded.Manifest); err != nil {
			t.Fatal(err)
		}
		if err := stack.UndoMod(loaded.Manifest.Mod.ID); err != nil {
			t.Fatal(err)
		}
		if stack.Len() != 0 || calls != 2*(i+1) {
			t.Fatalf("iteration %d: %d calls, %d mods", i, calls, stack.Len())
		}
	}

	// A valid change to the action must fail the lock, not merely parsing.
	edit := bytes.Replace(bundle.Manifest, []byte("demo.ready"), []byte("demo.other"), 1)
	if _, err := modpkg.ParseManifest(edit); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(loaded.ManifestPath, edit, 0600); err != nil {
		t.Fatal(err)
	}
	if loaded.Validate(false) == nil {
		t.Fatal("tampered rule accepted")
	}
	if err := os.WriteFile(loaded.ManifestPath, bundle.Manifest, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "voodoo.lock"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if loaded.Validate(false) == nil {
		t.Fatal("tampered lock accepted")
	}
}

func TestImportedTracePrivacy(t *testing.T) {
	r := recorder(t, TraceFilter{})
	r.Record(TraceEvent{Source: "bus", Topic: "demo", Data: []byte("1")})
	for _, data := range []string{`{"x":1,"x":2}`, `"[redacted]"`, `{"passphrase":"private"}`, `"\ud800"`} {
		s := r.Snapshot()
		s.Events[0].Data, s.Hints[0].Value = []byte(data), []byte(data)
		if _, err := Compile(t.Context(), s, "", "", 0); err == nil {
			t.Fatalf("imported unsafe event %s", data)
		}
	}
	n := testNode()
	n.Kind, n.Provider = graph.UIA, "uia"
	r.Mutation(n, "graph.write", "text", []byte("1"))
	s := r.Snapshot()
	s.Events[1].Data, s.Hints[1].Value = []byte(`"private"`), []byte(`"private"`)
	if _, err := Compile(t.Context(), s, "", "", 0); err == nil {
		t.Fatal("imported private UIA text")
	}
}
