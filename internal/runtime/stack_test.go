package runtime_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	rt "voodoo/internal/runtime"
	"voodoo/internal/sandbox"
	"voodoo/internal/target"
)

func manifest(t testing.TB, id string, priority int, sections string) rt.Manifest {
	t.Helper()
	m, err := modpkg.ParseManifest([]byte(fmt.Sprintf(`[mod]
schema=3
id=%q
priority=%d
capabilities=["net:example.test","bus","dom","graph"]
%s`, id, priority, sections)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func stack(t testing.TB, host rt.Host) *rt.Stack {
	t.Helper()
	s := rt.New(t.Context(), host)
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

const intercept = `[intercept.edit]
resource_type="Fetch"
url="https://example.test:*/api/*"
replace_from="$"
replace_to="%s$"
`

func TestSurgicalRemoval(t *testing.T) {
	s := stack(t, rt.Host{})
	ctx := t.Context()
	owned := map[string]bool{}
	for _, id := range []string{"C", "B", "A"} {
		m := manifest(t, id, map[string]int{"C": 3, "B": 2, "A": 1}[id], fmt.Sprintf(intercept, id))
		err := s.Install(ctx, m, rt.Hook{
			Target:    "header",
			Transform: func(_ context.Context, b []byte) ([]byte, error) { return append(b, id...), nil },
			Install: func(context.Context) (rt.Undo, error) {
				owned[id] = true
				return func(context.Context) error { delete(owned, id); return nil }, nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	original := []byte("original$")
	check := func(want string) {
		t.Helper()
		out, hits, err := s.Rewrite(ctx, "https://example.test:443/api/v1", "XHR", original)
		if err != nil || string(out) != "original"+want+"$" || string(original) != "original$" || len(hits) != len(want) {
			t.Fatal(string(out), hits, err)
		}
		for i := range want {
			if hits[i] != want[i:i+1]+"/edit" {
				t.Fatal("wrong order", hits)
			}
		}
		hooks, err := s.Transform(ctx, "header", []byte{'x'})
		if err != nil || string(hooks) != "x"+want {
			t.Fatal(string(hooks), err)
		}
		if len(owned) != len(want) {
			t.Fatal("resource leak", owned)
		}
		for _, id := range want {
			if !owned[string(id)] {
				t.Fatal("lost resource", id)
			}
		}
	}
	check("ABC")
	if err := s.UndoMod("B"); err != nil {
		t.Fatal(err)
	}
	check("AC")
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	check("")
	if err := s.Install(ctx, manifest(t, "new", 0, "")); err == nil {
		t.Fatal("installed on closed stack")
	}
}

func TestCompositionAndConflict(t *testing.T) {
	ctx := t.Context()
	s := stack(t, rt.Host{})
	for _, id := range []string{"b", "a"} {
		manifest := manifest(t, id, 1, fmt.Sprintf(intercept, id))
		if err := s.Install(ctx, manifest); err != nil {
			t.Fatal(err)
		}
		if err := s.Install(ctx, manifest); err == nil {
			t.Fatal("duplicate mod")
		}
	}
	if mods := s.Mods(); mods[0].ID != "a" || mods[1].ID != "b" {
		t.Fatal(mods)
	}
	for _, id := range []string{"m1", "m2"} {
		err := s.Install(ctx, manifest(t, id, 1, `[intercept.api]
url="https://example.test/a"
resource_type="Fetch"
body="ok"`))
		if (id == "m1") != (err == nil) {
			t.Fatal(id, err)
		}
	}
	first := rt.Hook{Target: "exclusive", Exclusive: true, Transform: func(_ context.Context, b []byte) ([]byte, error) { b[0] = 'Z'; return b, errors.New("broken") }}
	if err := s.Install(ctx, manifest(t, "x", 0, ""), first); err != nil {
		t.Fatal(err)
	}
	if err := s.Install(ctx, manifest(t, "y", 0, ""), first); err == nil {
		t.Fatal("missing hook conflict")
	}
	shared := first
	shared.Exclusive = false
	if err := s.Install(ctx, manifest(t, "shared", 0, ""), shared); err == nil {
		t.Fatal("shared hook displaced an exclusive owner")
	}
	original := []byte("abcdef")
	if out, err := s.Transform(ctx, "exclusive", original); err == nil || string(original) != "abcdef" || !bytes.Equal(out, original) {
		t.Fatal(string(out), err)
	}
}

func TestFailedUndoKeepsJournal(t *testing.T) {
	s := stack(t, rt.Host{})
	var order []string
	locked := true
	hook := func(name string) rt.Hook {
		return rt.Hook{Target: name, Install: func(context.Context) (rt.Undo, error) {
			return func(context.Context) error {
				if name == "second" && locked {
					return errors.New("locked")
				}
				order = append(order, name)
				return nil
			}, nil
		}}
	}
	if err := s.Install(t.Context(), manifest(t, "retry", 0, fmt.Sprintf(intercept, "x")), hook("first"), hook("second"), hook("third")); err != nil {
		t.Fatal(err)
	}
	if !s.HasMod("retry") || s.HasMod("missing") || s.Draining("retry") {
		t.Fatal("incorrect active mod membership")
	}
	if err := s.UndoMod("retry"); err == nil || !s.Draining("retry") || !slices.Equal(order, []string{"third"}) {
		t.Fatal(err, order)
	}
	if !s.HasMod("retry") {
		t.Fatal("failed undo lost the mod before retry")
	}
	out, hits, err := s.Rewrite(t.Context(), "https://example.test:80/api/x", "Fetch", []byte("$"))
	if err != nil || len(hits) != 0 || string(out) != "$" {
		t.Fatal("draining mod active", hits, err)
	}
	locked = false
	if err := s.UndoMod("retry"); err != nil || !slices.Equal(order, []string{"third", "second", "first"}) || len(s.Mods()) != 0 {
		t.Fatal(err, order)
	}
	if s.HasMod("retry") || s.Draining("retry") {
		t.Fatal("successful undo retained the mod")
	}
	broken := rt.Hook{Target: "fail", Install: func(context.Context) (rt.Undo, error) { return nil, errors.New("install failed") }}
	if err := s.Install(t.Context(), manifest(t, "retry", 0, ""), hook("a"), broken); err == nil || order[len(order)-1] != "a" || len(s.Mods()) != 0 {
		t.Fatal("failed install leaked", err, order)
	}
}

func TestParsedCapabilities(t *testing.T) {
	for _, section := range []string{
		`[intercept.bad]
url="https://evil.test/api/time"
resource_type="Fetch"
body="no"`,
		`[intercept.bad]
url="https://*.example.test/api/time"
resource_type="Fetch"
body="no"`,
		`[drivers.bad]
transport="stdio"
command="not-run"`,
		`[layer]
target="other"`,
	} {
		if err := rt.Validate(manifest(t, "x", 0, section)); !errors.Is(err, sandbox.ErrDenied) {
			t.Fatal("missing capability not blocked", section, err)
		}
	}
	for _, cap := range []string{"dom", "graph", "vdp", "layer", "bus", "room"} {
		m := rt.Manifest{Mod: rt.ModMeta{ID: "x", Schema: 3}, Rules: []rt.Rule{{Name: "x", Trigger: "apply", Action: "owned"}}}
		host := rt.Host{Actions: map[string]rt.Handler{"owned": {Requires: []string{cap}, Run: func(context.Context, string, rt.Rule, graph.Event) (rt.Undo, error) {
			t.Fatal("unauthorized action ran")
			return nil, nil
		}}}}
		if err := stack(t, host).Install(t.Context(), m); !errors.Is(err, sandbox.ErrDenied) {
			t.Fatal("unscoped action", cap, err)
		}
	}
}

func TestBusAndTimer(t *testing.T) {
	ctx := t.Context()
	triggered := make(chan string, 8)
	s := stack(t, rt.Host{Publish: func(ctx context.Context, topic string, data json.RawMessage) error {
		select {
		case triggered <- topic + "=" + string(data):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}})
	m := manifest(t, "rules", 0, `[rules.event]
trigger="bus:in"
predicate="data.n >= 10"
action="bus.publish"
args='{"topic":"out"}'
[rules.ready]
trigger="apply"
action="bus.publish"
args='{"topic":"ready","data":true}'
[rules.clock]
trigger="timer:100ms"
action="bus.publish"
args='{"topic":"tick","data":1}'
`)
	if err := s.Install(ctx, m); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int{9, 10} {
		if err := s.Dispatch(ctx, graph.Event{Topic: "bus.in", Data: json.RawMessage(fmt.Sprintf(`{"n":%d}`, n))}); err != nil {
			t.Fatal(err)
		}
	}
	for _, want := range []string{"ready=true", `out={"n":10}`, "tick=1"} {
		select {
		case got := <-triggered:
			if got != want {
				t.Fatalf("%q, expected %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for", want)
		}
	}
	if err := s.UndoMod("rules"); err != nil {
		t.Fatal(err)
	}
	if err := s.Dispatch(ctx, graph.Event{Topic: "bus.in", Data: json.RawMessage(`{"n":10}`)}); err != nil {
		t.Fatal(err)
	}
	before := len(triggered)
	time.Sleep(120 * time.Millisecond)
	if len(triggered) != before {
		t.Fatal("timer or event leaked after undo")
	}
}

func TestRefuseUnsafeRules(t *testing.T) {
	for _, spec := range []string{
		`trigger="timer:0s"`,
		`trigger="timer:1ns"`,
		`trigger="bus.test"`,
		`trigger="apply"
predicate="eval(1)"`,
		`trigger="anything"`,
	} {
		m := manifest(t, "bad", 0, "[rules.bad]\n"+spec+"\naction='bus.publish'\nargs='{\"topic\":\"test\"}'")
		if rt.Validate(m) == nil {
			t.Fatal("accepted", spec)
		}
	}
	m := manifest(t, "bad", 0, "[rules.bad]\ntrigger='apply'\naction='unregistered'")
	if err := stack(t, rt.Host{}).Install(t.Context(), m); err == nil {
		t.Error("unregistered action")
	}
}

func TestBoundedRewrites(t *testing.T) {
	r := target.Intercept{URL: "http://example.test/", Name: "x", ResourceType: "Fetch", Stage: "Response", ReplaceFrom: "a", ReplaceTo: strings.Repeat("x", 4096)}
	original := bytes.Repeat([]byte("a"), 4097)
	if _, err := rt.RewriteBody(original, r, nil); err == nil {
		t.Fatal("allowed oversized expansion")
	}
	r.Regex = true
	r.ReplaceTo = "$1"
	_, rx, err := r.Compile()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rt.RewriteBody(original, r, rx); err == nil {
		t.Fatal("unbounded regexp matches")
	}
	if got, err := rt.RewriteBody([]byte("abc"), r, rx); err != nil || string(got) != "$1bc" {
		t.Fatal(string(got), err)
	}
}

func TestCancelInFlight(t *testing.T) {
	ctx := t.Context()
	started := make(chan struct{})
	var undone atomic.Bool
	s := stack(t, rt.Host{Actions: map[string]rt.Handler{"track": {Requires: []string{"bus"}, Run: func(ctx context.Context, _ string, _ rt.Rule, _ graph.Event) (rt.Undo, error) {
		close(started)
		<-ctx.Done()
		return func(context.Context) error { undone.Store(true); return nil }, ctx.Err()
	}}}})
	if err := s.Install(ctx, manifest(t, "x", 0, "[rules.block]\ntrigger='bus.call'\naction='track'")); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	wg.Go(func() { _ = s.Dispatch(ctx, graph.Event{Topic: "bus.call"}) })
	<-started
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if !undone.Load() {
		t.Fatal("in-flight effect lost")
	}
}

func TestReadWhileReplacingMod(t *testing.T) {
	s := stack(t, rt.Host{})
	ctx := t.Context()
	a, b, c := manifest(t, "a", 1, fmt.Sprintf(intercept, "a")), manifest(t, "b", 2, fmt.Sprintf(intercept, "b")), manifest(t, "c", 3, fmt.Sprintf(intercept, "c"))
	for _, m := range []rt.Manifest{a, c} {
		if err := s.Install(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 100 {
				out, _, err := s.Rewrite(ctx, "https://example.test:80/api/doc", "Fetch", []byte("$"))
				if err != nil || string(out) != "ac$" && string(out) != "abc$" {
					t.Errorf("torn stack %s: %v", out, err)
					return
				}
				mods := s.Mods()
				mods[0].Capabilities[0] = "changed"
				if !s.HasMod("a") || !s.HasMod("c") || s.HasMod("missing") {
					t.Error("lost stable membership during replacement")
					return
				}
			}
		})
	}
	for range 25 {
		if err := s.Install(ctx, b); err != nil {
			t.Fatal(err)
		}
		if err := s.UndoMod("b"); err != nil {
			t.Fatal(err)
		}
	}
	wg.Wait()
	if s.Mods()[0].Capabilities[0] == "changed" {
		t.Fatal("caller modified active manifest")
	}
}

func TestHostPolicyAndEventIsolation(t *testing.T) {
	s := stack(t, rt.Host{Allow: func(_ string, cap string) error {
		if cap == "graph" {
			return sandbox.ErrDenied
		}
		return nil
	}})
	m := manifest(t, "denied", 0, "")
	if err := s.Install(t.Context(), m); !errors.Is(err, sandbox.ErrDenied) {
		t.Fatal("host grant bypassed", err)
	}
	m.Mod.Capabilities = nil
	m.Mod.Entry = ""
	if err := s.Install(t.Context(), m, rt.Hook{Target: "dom", Transform: func(_ context.Context, b []byte) ([]byte, error) { return b, nil }}); !errors.Is(err, sandbox.ErrDenied) {
		t.Fatal("DOM hook bypassed", err)
	}
	if err := s.Dispatch(t.Context(), graph.Event{Topic: "apply", Cell: "x"}); err == nil {
		t.Fatal("forged lifecycle event accepted")
	}
}

func BenchmarkRewriteThreeMods(b *testing.B) {
	s := stack(b, rt.Host{})
	for _, id := range []string{"a", "b", "c"} {
		if err := s.Install(b.Context(), manifest(b, id, 0, fmt.Sprintf(intercept, id))); err != nil {
			b.Fatal(err)
		}
	}
	payload := append(bytes.Repeat([]byte{'x'}, 4095), '$')
	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	for b.Loop() {
		if _, hits, err := s.Rewrite(b.Context(), "https://example.test:443/api/doc", "Fetch", payload); err != nil || len(hits) != 3 {
			b.Fatal(err)
		}
	}
}

func TestRulePreflightRejectsAmbiguousEffects(t *testing.T) {
	m := manifest(t, "guard", 0, "")
	m.Mod.Capabilities = append(m.Mod.Capabilities, "vdp")
	for _, r := range []rt.Rule{
		{Trigger: "apply", Action: "graph.write", Args: `{"node":"a","name":"text"}`},
		{Trigger: "apply", Action: "graph.invoke", Args: `{"name":"run"}`},
		{Trigger: "apply", Action: "graph.invoke", Selector: "*", Args: `{"node":"a","name":"run"}`},
		{Trigger: "apply", Action: "graph.invoke", Args: `{"node":"a","name":"run","extra":1}`},
		{Trigger: "apply", Action: "vdp.write", Args: `{"driver":"missing","name":"a","node":"b","value":1}`},
		{Trigger: "bus.in", Action: "bus.publish", Selector: "*", Args: `{"topic":"out"}`},
		{Trigger: "apply", Action: " "},
		{Trigger: "apply", Action: strings.Repeat("x", 129)},
	} {
		r.Name = "attempt"
		m.Rules = []rt.Rule{r}
		if rt.Validate(m) == nil {
			t.Errorf("accepted %+v", r)
		}
	}
	r := rt.Rule{Name: "publish", Trigger: "apply", Action: "bus.publish", Args: `{"topic":"ok"}`}
	m.Rules = []rt.Rule{r, r}
	if rt.Validate(m) == nil {
		t.Fatal("duplicate rule")
	}
	m.Rules = nil
	m.Drivers = []rt.DriverSpec{{Name: "d"}, {Name: "d"}}
	if rt.Validate(m) == nil {
		t.Fatal("duplicate driver")
	}
	s := stack(t, rt.Host{})
	m.Drivers = m.Drivers[:1]
	if err := s.Install(t.Context(), m); err == nil || !strings.Contains(err.Error(), "bridge unavailable") {
		t.Fatal(err)
	}
	m.Drivers = nil
	for _, trigger := range []string{"graph.changed", "cell:value", "apply"} {
		r.Trigger = trigger
		m.Rules = []rt.Rule{r}
		if err := s.Install(t.Context(), m); err == nil || !strings.Contains(err.Error(), "unavailable") {
			t.Fatal(trigger, err)
		}
	}
	if len(s.Mods()) != 0 {
		t.Fatal("failed preflight left installed mods")
	}
}

func TestCanceledAndRecursivePipelineRestoresInput(t *testing.T) {
	s := stack(t, rt.Host{})
	m := manifest(t, "guard", 0, fmt.Sprintf(intercept, "A"))
	ctx := t.Context()
	tooLarge := make([]byte, target.MaxInterceptBody+1)
	err := s.Install(ctx, m, rt.Hook{Target: "test", Transform: func(call context.Context, b []byte) ([]byte, error) {
		b[0] = '!'
		if s.Dispatch(call, graph.Event{Topic: "bus.e"}) == nil {
			t.Error("recursive dispatch")
		}
		if _, err := s.Transform(call, "test", b); err == nil {
			t.Error("recursive transform")
		}
		return tooLarge, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	original := []byte("ok$")
	for _, b := range [][]byte{original, tooLarge} {
		out, err := s.Transform(ctx, "test", b)
		if err == nil || &out[0] != &b[0] || string(original) != "ok$" {
			t.Fatal("failed transform didn't restore original", err)
		}
	}
	if _, _, err := s.Rewrite(ctx, "", "", tooLarge); err == nil {
		t.Fatal("oversized response")
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, err := s.Rewrite(canceled, "https://example.test:443/api/a", "Fetch", original); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, hits, err := s.Rewrite(ctx, "https://example.test:443/api/a", "Image", original); err != nil || len(hits) > 0 {
		t.Fatal(hits, err)
	}
	if out, err := s.Transform(ctx, "other", original); err != nil || &out[0] != &original[0] {
		t.Fatal(err)
	}
	if s.Dispatch(ctx, graph.Event{Topic: "bus.bad", Data: json.RawMessage("{")}) == nil {
		t.Fatal("invalid event")
	}
	if s.UndoMod("missing") == nil {
		t.Fatal("unknown mod")
	}
}
