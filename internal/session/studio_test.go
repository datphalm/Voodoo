package session

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/pkgmgr"
	"voodoo/internal/sidecar"
)

func testHost(t *testing.T) *host {
	t.Helper()
	return hostAt(t, isolatedData(t))
}

func hostAt(t *testing.T, root string) *host {
	t.Helper()
	sc, err := sidecar.StartServer(sidecar.Config{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	h := newHost(sc)
	t.Cleanup(func() {
		if err := errors.Join(h.close(), sc.Close()); err != nil {
			t.Error(err)
		}
	})
	return h
}

func TestStudioBoundBlueprint(t *testing.T) {
	h := testHost(t)
	ctx := t.Context()
	const bp = `{"id":"signal","target":"local","nodes":[{"id":"in","kind":"trigger","op":"apply"},{"id":"out","kind":"action","op":"bus.publish","args":{"topic":"workflow","data":{"score":7}}}],"edges":[{"from":"in","to":"out"}]}`
	call := func(op, body string) string {
		t.Helper()
		v, err := h.studioAPI(ctx, op, "local", json.RawMessage(body))
		if err != nil {
			t.Fatalf("%s: %v", op, err)
		}
		return string(raw(v))
	}
	if snapshot := call("trace.snapshot", "{}"); !strings.Contains(snapshot, `"recording":false`) {
		t.Fatal(snapshot)
	}
	call("trace.start", "{}")
	h.mu.Lock()
	w := h.work["local"]
	h.mu.Unlock()
	ch, err := w.events(ctx, graph.Subscription{Topics: []string{"workflow"}})
	if err != nil {
		t.Fatal(err)
	}
	if result := call("blueprint.apply", bp); !strings.Contains(result, "schema = 3") {
		t.Fatal(result)
	}
	select {
	case event := <-ch:
		if !bytes.Equal(event.Data, []byte(`{"score":7}`)) {
			t.Fatal(event)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("blueprint never published")
	}
	if snapshot := call("trace.snapshot", "{}"); !strings.Contains(snapshot, `"recording":true`) || !strings.Contains(snapshot, "workflow") {
		t.Fatal(snapshot)
	}
	if _, err := h.studioAPI(ctx, "blueprint.apply", "local", []byte(bp)); err == nil {
		t.Fatal("duplicate installation")
	}
	call("trace.stop", "{}")
	if wish := call("trace.wish", "{}"); !strings.Contains(wish, "workflow") {
		t.Fatal(wish)
	}
	call("blueprint.apply", strings.Replace(bp, `"signal"`, `"another"`, 1))
	b := h.backend()
	if mods, err := b.Mods(ctx, "local"); err != nil || len(mods) != 2 {
		t.Fatal(mods, err)
	}
	if err := b.Undo(ctx, "local", "signal"); err != nil {
		t.Fatal(err)
	}
	if mods, err := b.Mods(ctx, "local"); err != nil || len(mods) != 1 || mods[0].ID != "another" {
		t.Fatal(mods, err)
	}
	if err := b.Undo(ctx, "local", "signal"); err == nil {
		t.Fatal("duplicate undo")
	}
	if err := b.Undo(ctx, "local", "another"); err != nil {
		t.Fatal(err)
	}
	if got := call("watch.status", "{}"); got != "[]" {
		t.Fatal(got)
	}
	dir := filepath.Join(t.TempDir(), "local-package")
	if _, err := pkgmgr.Init(ctx, dir, ""); err != nil {
		t.Fatal(err)
	}
	if got := call("package.verify", string(raw(map[string]string{"path": dir}))); !strings.Contains(got, "local-package") {
		t.Fatal(got)
	}
}

func TestStudioRejectsEscalation(t *testing.T) {
	h := testHost(t)
	ctx := t.Context()
	for _, tc := range [][2]string{
		{"undo.all", "{}"}, {"blueprint.apply", `{"target":"chrome"}`}, {"blueprint.apply", `{"target":"local"}`},
		{"package.verify", `{"path":"gh:example/private"}`}, {"package.verify", `{"path":"//remote/test"}`},
		{"trace.start", `{"token":"leak"}`}, {"trace.snapshot", `{"event":-1}`}, {"trace.wish", `{}`}, {"trace.stop", `{"target":"alternate"}`},
		{"uia.query", `{"pid":0}`}, {"uia.query", `{"pid":1,"allowWrite":true}`},
		{"shader.install", `{"reload":"yes"}`}, {"shader.patch", `{"mod":"foreign"}`}, {"shader.patch", `{"mod":7}`}, {"shader.undo", `{"name":"other"}`}, {"shader.undo", `{"name":""}`}, {"shader.undo", `{"name":[]}`},
		{"shader.install", "{}"}, {"shader.inspect", "{}"}, {"shader.patch", `{"mod":"studio-lab","canvas":"c1","pass":"crt"}`}, {"shader.undo", `{"name":"studio-pass.c1"}`}, {"watch.status", "{bad"},
	} {
		if _, err := h.studioAPI(ctx, tc[0], "local", json.RawMessage(tc[1])); err == nil {
			t.Errorf("accepted %s %s", tc[0], tc[1])
		}
	}
	c, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := h.studioAPI(c, "watch.status", "local", []byte("{}")); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
