package session

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/graft"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/runtime"
	"voodoo/internal/testdata/winfixture"
)

func TestNativeScopeAndRollback(t *testing.T) {
	hwnd, editor, reader := winfixture.Editor(t)
	ctx := t.Context()
	pid := uint32(os.Getpid())
	h := testHost(t)
	c := testControl{t, h, "local"}
	q := Request{PID: pid, HWND: hwnd, Name: "scoped", Selector: "edit", Action: "values"}
	nodes := c.call("uia.query", q).([]graph.Node)
	if len(nodes) != 1 || !strings.HasPrefix(string(nodes[0].ID), "uia/") {
		t.Fatal("authorized edit", nodes)
	}
	if result := c.call("uia.query", q).([]graph.Node); len(result) != 1 || nodes[0].ID != result[0].ID {
		t.Fatal("provider changed")
	}
	read := func(want string) {
		t.Helper()
		cell, err := reader.Read(ctx, graph.CellRef{Node: graph.NodeID(strings.TrimPrefix(string(nodes[0].ID), "uia/")), Name: "value"})
		if err != nil || string(cell.Value) != string(raw(want)) {
			t.Fatalf("editor %q, want %q: %v", cell.Value, want, err)
		}
	}
	read("A note Ω")
	r := Request{PID: pid, HWND: hwnd, Selector: "edit", Value: raw("owned")}
	c.reject("uia.set-value", Request{PID: pid, HWND: hwnd, Selector: "missing", Value: raw("denied")})
	c.reject("uia.set-value", Request{PID: pid, HWND: hwnd, Selector: "[", Value: raw("denied")})
	c.call("uia.set-value", r)
	read("owned")
	w := h.work["local"]
	rule := runtime.Rule{Action: "uia.action", Args: `{"action":"set-value","selector":"edit","value":"via rule"}`}
	if _, _, err := w.bindAction(ctx, "other", rule); err == nil {
		t.Fatal("authorization crossed mods")
	}
	action, _, err := w.bindAction(ctx, "scoped", rule)
	if err != nil {
		t.Fatal(err)
	}
	undo, err := action(ctx, "scoped", rule, graph.Event{})
	if err != nil || undo == nil {
		t.Fatal("missing UIA rollback", err)
	}
	read("via rule")
	if err = undo(ctx); err != nil {
		t.Fatal(err)
	}
	read("owned")
	rule = runtime.Rule{Name: "status", Action: "layer", Args: `{"text":"$data","width":160,"height":40}`}
	paint, closeOverlay, err := w.bindAction(ctx, "scoped", rule)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"first", "next"} {
		if _, err := paint(ctx, "scoped", rule, graph.Event{Data: raw(s)}); err != nil {
			t.Fatal(err)
		}
	}
	if err := closeOverlay(ctx); err != nil {
		t.Fatal(err)
	}
	c.call("uia.tree", Request{PID: pid, HWND: hwnd, Limit: 4})
	if _, _, err := w.bindAction(ctx, "scoped", runtime.Rule{Action: "uia.action", Args: `{"action":"toggle","selector":"checkbox"}`}); err == nil {
		t.Fatal("stale grant")
	}
	c.call("undo.all", Request{})
	read("A note Ω")
	for _, req := range []Request{{HWND: editor, Action: "click", Config: raw(map[string]int{"x": 1, "y": 1})}, {HWND: editor, Action: "key", Name: "ArrowRight"}, {HWND: editor, Action: "text", Name: "ok"}} {
		c.call("ghost.window", req)
	}
	c.reject("ghost.window", Request{})
	c.reject("ghost.window", Request{HWND: editor, Action: "click", Config: raw("bad")})
	c.reject("ghost.window", Request{HWND: editor, Action: "other"})
	c.call("undo.target", Request{})
	if pending, err := journal.Default().Pending(ctx); err != nil || len(pending) != 0 {
		t.Fatal("native claims", len(pending), err)
	}
}

func TestNativePackagesAndGraft(t *testing.T) {
	if os.Getenv("VOODOO_LIVE_TEST") != "1" {
		t.Skip("requires interactive Windows DWM")
	}
	target, _, _ := winfixture.Editor(t)
	source, _, _ := winfixture.Editor(t)
	pid := uint32(os.Getpid())
	h := testHost(t)
	c := testControl{t, h, "local"}
	before := graft.Active()
	c.reject("layer.attach", Request{HWND: 1})
	layer := Request{HWND: target, Config: json.RawMessage(`{"width":300,"height":180}`)}
	c.call("layer.attach", layer)
	c.reject("layer.attach", layer)
	c.reject("graft.attach", Request{})
	c.reject("graft.attach", Request{Source: source, Config: raw("bad")})
	c.reject("graft.attach", Request{Source: 1})
	c.call("graft.attach", Request{Source: source})
	c.reject("graft.attach", Request{Source: source})
	if graft.Active() != before+1 || !c.call("graft.list", Request{}).(map[string]any)["mirror"].(bool) {
		t.Fatal("expected one DWM registration")
	}
	c.call("graft.detach", Request{})
	c.call("layer.detach", Request{})
	c.call("layer.attach", layer)
	c.call("graft.attach", Request{Source: source})
	c.call("undo.target", Request{})
	if graft.Active() != before {
		t.Fatal("DWM leak")
	}
	for _, id := range []string{"window-portal", "notepad-multiplayer"} {
		req := Request{PID: pid, HWND: target, Action: "locked", From: filepath.Join("..", "..", "mods", id), Name: id}
		bad := req
		bad.PID++
		c.reject("native.apply", bad)
		bad = req
		bad.From = filepath.Join(t.TempDir(), "missing")
		c.reject("native.apply", bad)
		bad = req
		bad.Name = "wrong"
		c.reject("native.apply", bad)
		if id == "window-portal" {
			c.reject("native.apply", req)
			req.Source = source
			bad = req
			bad.Config = raw("not a room")
			c.reject("native.apply", bad)
		} else {
			bad = req
			bad.Config = raw("bad")
			c.reject("native.apply", bad)
			bad.Config = raw(RelayConfig{})
			c.reject("native.apply", bad)
		}
		c.call("native.apply", req)
		if id == "window-portal" {
			if graft.Active() != before+1 {
				t.Fatal("portal unavailable")
			}
			c.reject("layer.detach", Request{})
			c.reject("uia.query", Request{PID: pid, HWND: source, Limit: 2})
		} else {
			if !strings.Contains(string(raw(c.call("relay.status", Request{}))), `"sync"`) {
				t.Fatal("missing co-op")
			}
			c.reject("relay.leave", Request{})
		}
		c.call("undo.mod", Request{Name: id})
		c.call("undo.target", Request{})
		if graft.Active() != before {
			t.Fatal("stale portal")
		}
	}
	if claims, err := journal.Default().Pending(t.Context()); err != nil || len(claims) != 0 {
		t.Fatal("unreleased resources", len(claims), err)
	}
}
