package audit_test

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	"voodoo/internal/trace"
)

// Exercise the saved-session parser, including the event/hint binding used by
// offline Wish graduation. No provider is connected and no rule is executed.
func FuzzTraceWish(f *testing.F) {
	// Generate a graph seed with a valid structural fingerprint so mutations
	// can reach node validation without having to guess the digest.
	r, err := trace.New("chrome", trace.TraceFilter{Capacity: 1})
	if err != nil {
		f.Fatal(err)
	}
	r.Mutation(graph.Node{ID: "cdp/1", Kind: graph.CDP, Provider: "cdp",
		Cells: []graph.StateCell{{Name: "visible", Writable: true}},
	}, "graph.write", "visible", []byte("true"))
	saved := r.Snapshot()
	if err := r.Close(); err != nil {
		f.Fatal(err)
	}
	if len(saved.Events) != 1 || len(saved.Hints) != 1 {
		f.Fatal("missing graph replay seed")
	}
	saved.Events[0].At = time.Unix(0, 0).UTC()
	seed, err := json.Marshal(saved)
	if err != nil {
		f.Fatal(err)
	}
	f.Add(seed)
	f.Add([]byte(`{"target":"chrome:isolated","events":[{"id":7,"source":"bus","topic":"tick","data":{"n":2}}],"hints":[{"event":7,"action":"bus.publish","topic":"tick","value":{"n":2}}]}`))
	f.Add([]byte(`{"target":"chrome","events":[{"id":1,"source":"bus","topic":"x","data":true}],"hints":[{"event":1,"action":"bus.publish","topic":"x","value":false}]}`))
	f.Add([]byte(`{"events":[{"id":18446744073709551616}]}`))
	f.Add([]byte(`{"target":"chrome","events":[`))
	f.Fuzz(func(t *testing.T, raw []byte) {
		var s trace.TraceSession
		if json.Unmarshal(raw, &s) != nil {
			return
		}
		bundle, err := trace.Compile(t.Context(), s, "replay", "", 0)
		if err != nil {
			return
		}
		m, err := modpkg.ParseManifest(bundle.Manifest)
		if err != nil || m.Mod.ID != "replay" || len(m.Rules) != 1 || len(s.Hints) == 0 {
			t.Fatalf("invalid replay artifact: %v", err)
		}
		id := s.Hints[len(s.Hints)-1].Event
		again, err := trace.Compile(t.Context(), s, "replay", "", id)
		if err != nil || !bytes.Equal(bundle.Manifest, again.Manifest) {
			t.Fatalf("explicit event changed replay: %v", err)
		}
		for i := range s.Events {
			if s.Events[i].ID == id {
				s.Events[i].Data = nil
			}
		}
		if _, err := trace.Compile(t.Context(), s, "replay", "", id); err == nil {
			t.Fatal("accepted hint without recorded event payload")
		}
	})
}
