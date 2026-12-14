package session

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"voodoo/internal/diff"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/runtime"
	"voodoo/internal/vdp"
	"voodoo/internal/wish"
)

func TestDriverHistoryAndUndo(t *testing.T) {
	dir := t.TempDir()
	exe := filepath.Join(dir, "fsclip.exe")
	if out, err := exec.Command("go", "build", "-o", exe, "../../cmd/voodoo-driver-fsclip").CombinedOutput(); err != nil {
		t.Fatalf("fsclip: %v %s", err, out)
	}
	path := filepath.Join(dir, "note")
	if err := os.WriteFile(path, []byte("base"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	h := testHost(t)
	c := testControl{t, h, "local"}
	driver := DriverRequest{Command: exe, Args: []string{"--write", "--path", path}}
	req := Request{Config: raw(driver)}
	c.call("vdp.connect", req)
	c.reject("vdp.connect", req)
	drvs := c.call("vdp.list", Request{}).([]vdp.Welcome)
	if len(drvs) != 1 || drvs[0].Driver != "fsclip" {
		t.Fatal(drvs)
	}
	backend := h.backend()
	if targets, err := backend.Targets(ctx); err != nil || len(targets) != 1 || targets[0].ID != "local" {
		t.Fatal(targets, err)
	}
	if nodes, err := backend.Graph(ctx, "local"); err != nil || len(nodes) != 1 {
		t.Fatal(nodes, err)
	}
	if err := backend.Checkout(ctx, "local", "main"); err == nil {
		t.Fatal("missing history")
	}
	if _, err := backend.Inspect(ctx, "wasm", []byte{0, 97, 115, 109, 1, 0, 0, 0}); err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Inspect(ctx, "protobuf", []byte{8, 3}); err != nil {
		t.Fatal(err)
	}
	c.call("studio.start", Request{})
	c.call("trace.start", Request{})
	nodes := c.call("graph.query", Request{Provider: "fsclip"}).([]graph.Node)
	if len(nodes) != 1 || nodes[0].ID != "fsclip/file/note" {
		t.Fatal(nodes)
	}
	ref := graph.CellRef{Node: nodes[0].ID, Name: "text"}
	scope := Scope{Cells: []graph.CellRef{ref}}
	check := func(want string) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil || string(data) != want {
			t.Fatalf("got %q, want %q: %v", data, want, err)
		}
	}
	write := func(value string) {
		t.Helper()
		e := c.call("graph.write", Request{Node: ref.Node, Name: ref.Name, Value: raw(value)}).(graph.Effect)
		if e.UndoID != "" {
			t.Fatal("leaked driver rollback")
		}
		check(value)
	}
	if cell := c.call("graph.read", Request{Node: ref.Node, Name: ref.Name}).(graph.StateCell); string(cell.Value) != `"base"` {
		t.Fatal(cell)
	}
	c.reject("diff.capture", Request{})
	c.reject("diff.capture", Request{Name: "missing", Scope: Scope{Browser: diff.Browser{Globals: []string{"owned"}}}})
	c.reject("diff.capture", Request{Name: "missing", Scope: Scope{Cells: []graph.CellRef{{Node: "missing/x", Name: "text"}}}})
	c.call("diff.capture", Request{Name: "a", Scope: scope})
	c.call("branch.list", Request{Scope: scope})
	c.reject("branch.fork", Request{Name: "bad", Scope: scope})
	c.reject("vdp.disconnect", Request{Name: "fsclip"})
	c.reject("vdp.connect", req)
	c.call("branch.fork", Request{Name: "other"})
	write("sibling")
	c.call("branch.checkpoint", Request{})
	write("temporary")
	c.call("branch.checkpoint", Request{})
	c.call("branch.rewind", Request{})
	check("sibling")
	c.call("diff.capture", Request{Name: "b", Scope: scope})
	for _, op := range []string{"diff.compare", "branch.diff"} {
		r := Request{From: "a", To: "b"}
		if op == "branch.diff" {
			r.From, r.To = "main", "other"
		}
		delta := raw(c.call(op, r))
		if !bytes.Contains(delta, []byte("sibling")) || !bytes.Contains(delta, []byte("base")) {
			t.Fatal(op, string(delta))
		}
	}
	c.reject("diff.compare", Request{From: "a", To: "c"})
	c.call("diff.drop", Request{Name: "a"})
	c.reject("diff.drop", Request{Name: "a"})
	c.call("branch.checkout", Request{Name: "main"})
	check("base")
	c.call("branch.merge", Request{Name: "other"})
	check("sibling")
	if branches, err := backend.Branches(ctx, "local"); err != nil || len(branches) != 2 {
		t.Fatal(branches, err)
	}
	if err := backend.Checkout(ctx, "local", "other"); err != nil {
		t.Fatal(err)
	}
	if events := raw(c.call("trace.stop", Request{})); !bytes.Contains(events, []byte("graph.write")) {
		t.Fatal(string(events))
	}
	spec := wish.Spec{ID: "signal", Target: "local", Action: "bus.publish", Topic: "owned", Value: raw("hello"), Snapshot: nodes}
	manifest := c.call("wish.compile", Request{Config: raw(spec)}).(map[string]string)["manifest"]
	if manifest == "" {
		t.Fatal("empty wish")
	}
	c.call("wish.verify", Request{Value: raw(manifest)})
	c.call("undo.all", Request{})
	check("base")

	h.mu.Lock()
	w, err := h.workspace("local")
	h.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	p, err := w.driver(ctx, runtime.DriverSpec{Transport: "stdio", Command: exe, Args: driver.Args})
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	t.Setenv("VOODOO_VDP_TOKEN", "")
	if _, err := w.driver(ctx, runtime.DriverSpec{}); err == nil {
		t.Fatal("driver without session")
	}
	for _, abrupt := range []bool{false, true} {
		hello, err := vdp.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		pipe := vdp.PipePrefix + hello.Session
		child := exec.CommandContext(ctx, exe, "--path", path, "--pipe", pipe)
		child.Env = append(child.Environ(), "VOODOO_VDP_SESSION="+hello.Session, "VOODOO_VDP_TOKEN="+hello.Token)
		if err := child.Start(); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- child.Wait() }()
		t.Cleanup(func() { _ = child.Process.Kill() })
		c.call("vdp.connect", Request{Config: raw(DriverRequest{Pipe: pipe, Hello: hello})})
		if abrupt {
			if err := child.Process.Kill(); err != nil {
				t.Fatal(err)
			}
		} else {
			c.call("vdp.disconnect", Request{Name: "fsclip"})
		}
		select {
		case err := <-done:
			if (err != nil) != abrupt {
				t.Fatal(err)
			}
		case <-time.After(4 * time.Second):
			t.Fatal("driver did not exit")
		}
		for end := time.Now().Add(3 * time.Second); len(c.call("vdp.list", Request{}).([]vdp.Welcome)) != 0; {
			if time.Now().After(end) {
				t.Fatal("dead driver stayed registered")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	c.call("undo.all", Request{})
	pending, err := journal.Default().Pending(ctx)
	if err != nil || len(pending) != 0 {
		b, _ := json.Marshal(pending)
		t.Fatal("driver receipt survived", string(b), err)
	}
}
