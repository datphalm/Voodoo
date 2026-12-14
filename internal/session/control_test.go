package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/runtime"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

type testControl struct {
	t   *testing.T
	h   *host
	key string
}

func (c testControl) call(op string, r Request) any {
	c.t.Helper()
	if r.Target == "" {
		r.Target = c.key
	}
	v, err := c.h.run(c.t.Context(), op, raw(r))
	if err != nil {
		c.t.Fatalf("%s: %v", op, err)
	}
	return v
}
func (c testControl) reject(op string, r Request) {
	c.t.Helper()
	if r.Target == "" {
		r.Target = c.key
	}
	if _, err := c.h.run(c.t.Context(), op, raw(r)); err == nil {
		c.t.Fatalf("%s accepted invalid request", op)
	}
}

func TestLocalControlLifecycle(t *testing.T) {
	h := testHost(t)
	ctx := t.Context()
	c := testControl{t, h, "local"}
	if _, err := h.run(ctx, "mcp.event", nil); err == nil {
		t.Fatal("malformed event")
	}
	if _, err := h.run(ctx, "mods", nil); err == nil {
		t.Fatal("malformed request")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.run(cancelled, "mods", raw(Request{})); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	c.reject("diff.drop", Request{})
	c.reject("apply", Request{Target: "absent"})
	c.reject("graph.query", Request{Target: "absent"})
	c.reject("watch.start", Request{})
	c.reject("watch.remove", Request{Name: "unwatched"})
	c.call("watch.stop", Request{})
	c.call("watch.status", Request{})
	c.call("studio.status", Request{})
	c.reject("studio.start", Request{Port: -1})
	start := c.call("studio.start", Request{}).(map[string]any)
	if start["token"] == "" || start["url"] != c.call("studio.start", Request{}).(map[string]any)["url"] {
		t.Fatal("unexpected Studio restart")
	}
	if strings.Contains(string(raw(c.call("studio.status", Request{}))), "token") {
		t.Fatal("status exposed credentials")
	}
	c.call("mcp.event", Request{})
	c.call("targets", Request{})
	for _, op := range []string{"intercepts", "trace.stop", "shader.inspect", "uia.invoke", "uia.commands", "ghost.cdp", "layer.attach", "graft.attach", "vdp.disconnect", "branch.checkout", "undo.mod", "native.apply", "invalid"} {
		c.reject(op, Request{})
	}
	c.reject("uia.invoke", Request{PID: 1})
	c.reject("uia.query", Request{Action: "values"})
	c.reject("uia.query", Request{Action: "values", PID: 42, Config: raw(map[string]int{"PID": 43})})
	c.reject("uia.query", Request{HWND: 2, Config: raw(map[string]int{"HWND": 3})})
	c.reject("uia.query", Request{Name: "mod"})
	c.reject("uia.tree", Request{Config: raw(42)})
	c.reject("uia.query", Request{Config: raw(map[string]string{"ID": "other"})})
	c.reject("graph.watch", Request{DurationMS: 31000})
	c.reject("graph.watch", Request{Limit: 257})
	c.reject("graph.write", Request{})
	c.reject("wish.compile", Request{Config: raw(4)})
	c.reject("wish.verify", Request{Value: raw(4)})
	c.reject("wish.verify", Request{Value: raw("invalid")})
	c.reject("heal.deep", Request{})
	c.reject("trace.start", Request{Config: raw(true)})
	c.call("trace.start", Request{})
	c.reject("trace.start", Request{})
	c.call("trace.snapshot", Request{})
	c.call("trace.stop", Request{})
	c.reject("shader.patch", Request{Name: "@rule/foo"})
	c.reject("undo.mod", Request{Name: "missing"})
	c.call("mods", Request{})
	c.call("vdp.list", Request{})
	for _, d := range []any{true, DriverRequest{}, DriverRequest{Pipe: "named", Command: "named"}, DriverRequest{Pipe: "invalid"}, DriverRequest{Command: filepath.Join(t.TempDir(), "missing")}} {
		c.reject("vdp.connect", Request{Config: raw(d)})
	}
	for _, kind := range []string{"relay", "expose"} {
		status := kind + ".status"
		if c.call(status, Request{}).(map[string]bool)["running"] {
			t.Fatal(kind)
		}
	}
	for _, op := range []string{"relay.serve", "relay.join", "expose.start", "replay.start", "layer.attach"} {
		c.reject(op, Request{Config: raw(map[string]int{"unknown": 1})})
	}
	c.reject("expose.start", Request{Port: -1})
	c.reject("expose.start", Request{Config: []byte(`{"origins":["*"]}`)})
	ex := c.call("expose.start", Request{}).(map[string]string)
	c.reject("expose.start", Request{})
	if c.call("expose.status", Request{Action: "credentials"}).(map[string]any)["token"] != ex["token"] {
		t.Fatal("wrong expose token")
	}
	if _, ok := c.call("expose.status", Request{}).(map[string]any)["token"]; ok {
		t.Fatal("token disclosure")
	}
	c.call("expose.stop", Request{})
	tape := Request{Config: []byte(`{"tape":{"exchanges":[{"method":"GET","path":"/owned","body":"b2s="}]}}`)}
	c.reject("replay.start", Request{Config: tape.Config, Port: -1})
	c.call("replay.start", tape)
	c.reject("replay.start", tape)
	c.call("replay.stop", Request{})
	c.reject("relay.serve", Request{Config: raw(RelayConfig{Addr: "bad"})})
	creds := c.call("relay.serve", Request{}).(map[string]string)
	c.reject("relay.serve", Request{})
	if c.call("relay.status", Request{Action: "credentials"}).(map[string]string)["roomToken"] != creds["roomToken"] {
		t.Fatal("missing room")
	}
	if strings.Contains(string(raw(c.call("relay.status", Request{}))), creds["roomToken"]) {
		t.Fatal("relay credentials in status")
	}
	join := Request{Config: raw(RelayConfig{Code: creds["code"], Token: creds["roomToken"], URL: creds["url"]})}
	c.reject("relay.join", Request{Config: raw(RelayConfig{})})
	c.call("relay.join", join)
	c.reject("relay.join", join)
	c.call("relay.leave", Request{})
	c.call("studio.stop", Request{})
	c.call("studio.stop", Request{})
	c.call("undo.target", Request{Target: "absent"})
	c.call("undo.all", Request{})
	if err := h.close(); err != nil {
		t.Fatal(err)
	}
	c.reject("graph.query", Request{})
}

func TestLocalEventLimitsAndResources(t *testing.T) {
	h := testHost(t)
	ctx := t.Context()
	c := testControl{t, h, "local"}
	h.mu.Lock()
	w, err := h.workspace("local")
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if h.enqueue(busMessage{event: graph.Event{Topic: strings.Repeat("x", 129)}}) || w.publish(ctx, strings.Repeat("x", 129), nil) == nil || w.publish(context.WithValue(ctx, busDepth{}, 8), "event", nil) == nil || !errors.Is(w.publish(cancelled, "event", nil), context.Canceled) {
		t.Fatal("unbounded event")
	}
	ch, err := w.events(ctx, graph.Subscription{Topics: []string{"*"}})
	if err != nil {
		t.Fatal(err)
	}
	for i := range 100 {
		w.record(graph.Event{Topic: "owned", Data: raw(i)})
	}
	read := 0
	for range ch {
		read++
	}
	if read != 16 || len(w.trace) != 64 || string(w.trace[0].Data) != "36" {
		t.Fatal("listener retention", read, len(w.trace))
	}
	for range 64 {
		if _, err := w.events(ctx, graph.Subscription{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := w.events(ctx, graph.Subscription{}); err == nil {
		t.Fatal("exceeded subscription limit")
	}
	if _, err := w.installResource(ctx, "owner", "expose", Request{}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.installResource(ctx, "second", "expose", Request{}); err == nil {
		t.Fatal("duplicate owner")
	}
	c.reject("expose.stop", Request{})
	c.call("relay.serve", Request{})
	c.call("replay.start", Request{Config: []byte(`{"tape":{"exchanges":[{"method":"GET","path":"/owned"}]}}`)})
	c.call("studio.start", Request{})
	w.observe("protobuf", []byte{8, 1})
	w.report(errors.New("controlled failure"))
	if len(h.dashboard().Events) != 12 {
		t.Fatal("dashboard retention")
	}
	for name, args := range map[string]string{"uia.attach": "{}", "branch.start": `{"cells":[{"name":"unsafe"}]}`, "graft.attach": "{}", "shader.install": "1", "room.sync": "{}"} {
		if _, err := w.actions()[name].Run(ctx, "test", runtime.Rule{Args: args}, graph.Event{}); err == nil {
			t.Fatal(name)
		}
	}
	c.call("undo.target", Request{})
	if _, err := w.events(ctx, graph.Subscription{}); err == nil {
		t.Fatal("listener survived release")
	}
}

func TestClientWithStoppedAndActiveSidecar(t *testing.T) {
	ctx := t.Context()
	isolatedData(t)
	for _, op := range []string{"studio.status", "expose.stop", "relay.leave", "watch.status", "vdp.list"} {
		b, err := Do(ctx, op, Request{})
		if err != nil || !json.Valid(b) {
			t.Fatal(op, err)
		}
	}
	for _, op := range []string{"undo.target", "driver.unknown", "diff.compare", "trace.stop"} {
		if _, err := Do(ctx, op, Request{Target: "missing"}); err == nil {
			t.Fatal(op)
		}
	}
	if _, err := UndoAll(ctx, nil, nil, false); err != nil {
		t.Fatal(err)
	}
	s := target.Session{AppID: "owned", Isolated: true, PID: os.Getpid(), KeeperToken: "secret", BrowserWSURL: "ws://127.0.0.1:1/private"}
	if err := target.SaveSession(s); err != nil {
		t.Fatal(err)
	}
	if TargetKey("", true) != "" || TargetKey("local", true) != "local" || TargetKey("owned", false) != "owned:isolated" || TargetKey("owned:isolated", true) != "owned:isolated" || TargetKey("other", true) != "other:isolated" || TargetKey("other", false) != "other" {
		t.Fatal("session key selection")
	}
	if err := target.SavePatch(target.PatchRecord{AppID: "pending"}); err != nil {
		t.Fatal(err)
	}
	if err := target.SaveAppliedMod(target.AppliedMod{AppID: "owned", ModID: "example"}); err != nil {
		t.Fatal(err)
	}
	var attempted []string
	resolve := func(_ context.Context, id string) (target.App, error) {
		attempted = append(attempted, id)
		return target.App{}, fmt.Errorf("missing %s", id)
	}
	if _, err := UndoAll(ctx, nil, resolve, false); err == nil || len(attempted) != 2 || !slices.Contains(attempted, "pending") || !slices.Contains(attempted, "owned") {
		t.Fatal("dropped undo error", attempted, err)
	}
	s.ClearKeeper()
	if err := target.DeletePatch("pending"); err != nil {
		t.Fatal(err)
	}
	if _, err := Dashboard(ctx); err != nil {
		t.Fatal(err)
	}
	run, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sidecar.ServeForeground(run, 0, New) }()
	for {
		if info, _ := sidecar.Active(ctx); info != nil && info.PID == os.Getpid() {
			break
		}
		select {
		case err := <-done:
			t.Fatal("startup", err)
		case <-run.Done():
			t.Fatal(run.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
	defer func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
	}()
	if _, err := Do(ctx, "mods", Request{Target: "owned:isolated"}); err == nil {
		t.Fatal("accepted stale session")
	}
	if _, err := Do(ctx, "studio.start", Request{}); err != nil {
		t.Fatal(err)
	}
	if _, err := Do(ctx, "mods", Request{}); err != nil {
		t.Fatal(err)
	}
	if b, err := Doctor(ctx); err != nil || strings.Contains(string(b), "/private") || !strings.Contains(string(b), "example") {
		t.Fatal("diagnostic", err)
	}
	if snap, err := Dashboard(ctx); err != nil || len(snap.Targets) != 1 || snap.Latency <= 0 {
		t.Fatal(snap, err)
	}
	if _, err := UndoAll(ctx, nil, resolve, false); err != nil {
		t.Fatal(err)
	}
	if info, _ := sidecar.Active(ctx); info != nil {
		t.Fatal("Sidecar survived undo")
	}
	if pending, err := journal.Default().Pending(ctx); err != nil || len(pending) != 0 {
		t.Fatal("stale claim", err)
	}
}
