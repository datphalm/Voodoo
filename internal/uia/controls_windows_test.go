package uia

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/graph"
)

var (
	clicks    atomic.Int32
	comctl    = syscall.NewLazyDLL("comctl32.dll")
	defProc   = comctl.NewProc("DefSubclassProc")
	clickProc = syscall.NewCallback(func(hwnd, msg, w, l, _, _ uintptr) uintptr {
		if msg == 0x111 && w == 904 {
			clicks.Add(1)
		} // WM_COMMAND / BN_CLICKED
		r, _, _ := defProc.Call(hwnd, msg, w, l)
		return r
	})
	sendMessage = user.NewProc("SendMessageW")
)

type fixture struct {
	root, edit, check, button, secret, list, tri, readOnly uintptr
	ids                                                    map[string]graph.NodeID
}

func testControls(t *testing.T) *fixture {
	t.Helper()
	w := &fixture{ids: make(map[string]graph.NodeID)}
	w.root = ownedWindow(t, func(hwnd uintptr) {
		create := func(class, title string, y, style, id uintptr) uintptr {
			c, _ := syscall.UTF16PtrFromString(class)
			text, _ := syscall.UTF16PtrFromString(title)
			h, _, _ := user.NewProc("CreateWindowExW").Call(0, uintptr(unsafe.Pointer(c)), uintptr(unsafe.Pointer(text)), 0x50010000|style, 8, y, 220, 60, hwnd, id, 0, 0)
			return h
		}
		w.edit = create("EDIT", "before π", 1, 0, 901)
		w.check = create("BUTTON", "Check me", 35, 3, 902)
		w.secret = create("EDIT", "private", 65, 0x20, 903)
		w.button = create("BUTTON", "Press me", 95, 0, 904)
		comctl.NewProc("InitCommonControls").Call()
		w.list = create("SysListView32", "", 125, 0x0003, 905)
		w.tri = create("BUTTON", "Tristate", 190, 6, 906)
		w.readOnly = create("EDIT", "locked", 220, 0x800, 907)
		for i, v := range []string{"Alpha", "Beta", "Gamma"} {
			text, _ := syscall.UTF16PtrFromString(v)
			item := struct {
				mask, index, sub, state, stateMask uint32
				text                               *uint16
				tail                               [88]byte
			}{mask: 9, index: uint32(i), stateMask: 2, text: text}
			if i == 0 {
				item.state = 2
			}
			sendMessage.Call(w.list, 0x104d, 0, uintptr(unsafe.Pointer(&item))) // LVM_INSERTITEMW
		}
		if ok, _, _ := comctl.NewProc("SetWindowSubclass").Call(hwnd, clickProc, 1, 0); ok == 0 {
			w.button = 0
		}
	})
	if w.edit == 0 || w.check == 0 || w.button == 0 || w.list == 0 || w.secret == 0 || w.tri == 0 || w.readOnly == 0 {
		t.Fatal("standard controls unavailable")
	}
	return w
}

func (w *fixture) open(t *testing.T, j *Journal) *Provider {
	t.Helper()
	p, err := New(t.Context(), Options{HWND: w.root, AllowWrite: true, Journal: j})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := p.Close(); err != nil {
			t.Error(err)
		}
	})
	nodes, err := p.Query(t.Context(), graph.Selector{})
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range nodes {
		var h uintptr
		_ = json.Unmarshal(n.Attributes["hwnd"], &h)
		for name, id := range map[string]uintptr{"edit": w.edit, "check": w.check, "button": w.button, "secret": w.secret, "list": w.list, "tri": w.tri, "readOnly": w.readOnly} {
			if id == h {
				w.ids[name] = n.ID
			}
		}
		if n.Role == "listitem" {
			w.ids[n.Name] = n.ID
		}
	}
	for _, id := range []string{"edit", "check", "button", "secret", "list", "tri", "readOnly", "Alpha", "Beta", "Gamma"} {
		if w.ids[id] == "" {
			t.Fatalf("missing UIA node %s", id)
		}
	}
	return p
}

func (w *fixture) read(t *testing.T, p *Provider, id, cell string) graph.StateCell {
	t.Helper()
	r, err := p.Read(t.Context(), graph.CellRef{Node: w.ids[id], Name: cell})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (w *fixture) invoke(t *testing.T, p *Provider, id, action string) graph.Effect {
	t.Helper()
	r, err := p.Invoke(t.Context(), graph.Action{Node: w.ids[id], Name: action})
	if err != nil {
		t.Fatalf("%s %s: %v", id, action, err)
	}
	return r
}

func TestControlPatterns(t *testing.T) {
	w := testControls(t)
	var claims []Receipt
	var released []string
	p := w.open(t, &Journal{
		Claim:   func(_ context.Context, r Receipt) error { claims = append(claims, r); return nil },
		Release: func(_ context.Context, id string) error { released = append(released, id); return nil },
	})
	ctx := t.Context()
	before := w.read(t, p, "edit", "value")
	if !before.Writable || string(before.Value) != `"before π"` {
		t.Fatalf("invalid edit: %+v", before)
	}
	effect, err := p.Write(ctx, graph.Write{Cell: graph.CellRef{Node: w.ids["edit"], Name: "value"}, Value: json.RawMessage(`"voodoo 🦎"`), Expected: &before.Revision})
	if err != nil || effect.UndoID == "" {
		t.Fatalf("write: %v, %+v", err, effect)
	}
	if got := w.read(t, p, "edit", "value"); !bytes.Equal(got.Value, effect.Value) || got.Revision <= before.Revision {
		t.Fatalf("value after write: %+v", got)
	}
	if _, err := p.Write(ctx, graph.Write{Cell: graph.CellRef{Node: w.ids["edit"], Name: "value"}, Value: before.Value, Expected: &before.Revision}); err == nil {
		t.Fatal("accepted stale revision")
	}
	if err := p.Rollback(ctx, effect.UndoID); err != nil {
		t.Fatal(err)
	}
	if got := w.read(t, p, "edit", "value"); !bytes.Equal(got.Value, before.Value) {
		t.Fatalf("value after rollback: %s", got.Value)
	}

	clicks.Store(0)
	if r := w.invoke(t, p, "button", "invoke"); r.UndoID != "" {
		t.Fatal("irreversible invoke returned a receipt")
	}
	deadline := time.Now().Add(time.Second)
	for clicks.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if clicks.Load() != 1 {
		t.Fatalf("button clicked %d times", clicks.Load())
	}

	for _, name := range []string{"check", "tri"} {
		r := w.invoke(t, p, name, "toggle")
		if string(w.read(t, p, name, "toggle").Value) != "1" {
			t.Fatalf("%s not toggled", name)
		}
		if name == "tri" {
			mid := w.invoke(t, p, name, "toggle")
			if string(w.read(t, p, name, "toggle").Value) != "2" {
				t.Fatal("tri-state toggle did not reach indeterminate")
			}
			if err := p.Rollback(ctx, mid.UndoID); err != nil {
				t.Fatal(err)
			}
		}
		if err := p.Rollback(ctx, r.UndoID); err != nil {
			t.Fatal(err)
		}
		if string(w.read(t, p, name, "toggle").Value) != "0" {
			t.Fatalf("%s not restored", name)
		}
	}
	selectItem := w.invoke(t, p, "Beta", "select")
	if string(w.read(t, p, "Beta", "selected").Value) != "true" {
		t.Fatal("item not selected")
	}
	remove := w.invoke(t, p, "Beta", "remove-from-selection")
	if string(w.read(t, p, "Beta", "selected").Value) != "false" {
		t.Fatal("item still selected")
	}
	if err := p.Rollback(ctx, remove.UndoID); err != nil {
		t.Fatal(err)
	}
	if err := p.Rollback(ctx, selectItem.UndoID); err != nil {
		t.Fatal(err)
	}
	if string(w.read(t, p, "Alpha", "selected").Value) != "true" {
		t.Fatal("previous selection not restored")
	}
	if len(claims) != 6 || len(released) != len(claims) {
		t.Fatalf("claims=%d releases=%d", len(claims), len(released))
	}
	for _, r := range claims {
		if !slices.Contains(released, r.ID) {
			t.Fatalf("outstanding %s", r.ID)
		}
	}
}

func (w *fixture) set(text string) {
	buf, _ := syscall.UTF16PtrFromString(text)
	sendMessage.Call(w.edit, 0xc, 0, uintptr(unsafe.Pointer(buf)))
}

func (w *fixture) text() string {
	var buf [256]uint16
	sendMessage.Call(w.edit, 0xd, uintptr(len(buf)), uintptr(unsafe.Pointer(&buf[0])))
	return syscall.UTF16ToString(buf[:])
}

func TestTargetAuthorization(t *testing.T) {
	ctx := t.Context()
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := New(cancelled, Options{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, opt := range []Options{{AllowWrite: true}, {ReadValues: true}, {Depth: 33}, {Limit: -1}, {Journal: &Journal{}}, {HWND: ^uintptr(0)}} {
		if p, err := New(ctx, opt); err == nil {
			p.Close()
			t.Fatalf("accepted %+v", opt)
		}
	}
	var decoded Options
	if err := json.Unmarshal([]byte(`{"PID":1,"AllowWrite":true,"ReadValues":true,"Journal":{}}`), &decoded); err != nil || decoded.AllowWrite || decoded.ReadValues || decoded.Journal != nil {
		t.Fatalf("options allowed privilege escalation: %+v %v", decoded, err)
	}
	w := testControls(t)
	p := w.open(t, nil)
	for _, ref := range []graph.CellRef{{Node: w.ids["secret"], Name: "value"}, {Node: "missing", Name: "value"}, {Node: w.ids["edit"], Name: "missing"}} {
		if _, err := p.Read(ctx, ref); err == nil {
			t.Errorf("unexpected read of %v", ref)
		}
	}
	if cell := w.read(t, p, "readOnly", "value"); cell.Writable {
		t.Fatal("read-only edit marked writable")
	}
	if _, err := p.Write(ctx, graph.Write{Cell: graph.CellRef{Node: w.ids["edit"], Name: "name"}}); !errors.Is(err, ErrReadOnly) {
		t.Fatal(err)
	}
	if _, err := p.Write(cancelled, graph.Write{Cell: graph.CellRef{Node: w.ids["edit"], Name: "value"}}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, a := range []graph.Action{
		{Node: w.ids["edit"], Name: "toggle"},
		{Node: w.ids["secret"], Name: "set-value", Args: json.RawMessage(`"no"`)},
		{Node: w.ids["readOnly"], Name: "set-value", Args: json.RawMessage(`"no"`)},
		{Node: w.ids["button"], Name: "invoke", Args: json.RawMessage("true")},
		{Node: w.ids["edit"], Name: "invalid"},
		{Node: w.ids["edit"], Name: "set-value", Args: json.RawMessage(`{"value":"a","x":2}`)},
		{Node: "w123~0", Name: "invoke"},
		{Node: "123.4", Name: "select"},
		{Node: "missing", Name: "inspect"},
	} {
		if _, err := p.Invoke(ctx, a); err == nil {
			t.Errorf("invalid action accepted: %+v", a)
		}
	}
	if err := p.Rollback(ctx, "missing"); err == nil {
		t.Fatal("missing rollback succeeded")
	}
	for _, payload := range []string{"", "null", "42", `"x\u0000"`, "\"" + strings.Repeat("x", maxValue+1) + "\"", "\"\xff\"", `"unterminated`} {
		if _, err := decodeValue([]byte(payload)); err == nil {
			t.Errorf("invalid value accepted: %q", payload[:min(32, len(payload))])
		}
	}
	if w.text() != "before π" {
		t.Fatalf("unauthorized write: %q", w.text())
	}
	for _, values := range []bool{false, true} {
		readOnly, err := New(ctx, Options{PID: uint32(os.Getpid()), ReadValues: values})
		if err != nil {
			t.Fatal(err)
		}
		got, err := readOnly.Read(ctx, graph.CellRef{Node: w.ids["edit"], Name: "value"})
		if (err == nil) != values || got.Writable {
			t.Errorf("read-only observer %v: %+v %v", values, got, err)
		}
		if _, err := readOnly.Invoke(ctx, graph.Action{Name: "toggle", Node: w.ids["check"]}); !errors.Is(err, ErrReadOnly) {
			t.Error(err)
		}
		if err := readOnly.Rollback(ctx, "x"); !errors.Is(err, ErrReadOnly) {
			t.Error(err)
		}
		if err := readOnly.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Invoke(ctx, graph.Action{Node: w.ids["button"], Name: "invoke"}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestJournalRecovery(t *testing.T) {
	ctx := t.Context()
	w := testControls(t)
	var saved Receipt
	releases := 0
	p := w.open(t, &Journal{
		Claim: func(_ context.Context, r Receipt) error {
			if w.text() != "before π" {
				return errors.New("journal claim came after mutation")
			}
			raw, err := json.Marshal(r)
			if err != nil {
				return err
			}
			return json.Unmarshal(raw, &saved)
		},
		Release: func(_ context.Context, id string) error {
			if id != saved.ID || w.text() != "before π" {
				return errors.New("release before restore")
			}
			releases++
			return nil
		},
	})
	effect, err := p.Invoke(ctx, graph.Action{Node: w.ids["edit"], Name: "set-value", Args: json.RawMessage(`{"value":"changed"}`)})
	if err != nil || w.text() != "changed" || effect.UndoID != saved.ID || saved.PID != uint32(os.Getpid()) || saved.HWND != w.root {
		t.Fatalf("bad claim %+v: %v", saved, err)
	}
	w.set("external")
	if err := p.Rollback(ctx, effect.UndoID); err == nil || w.text() != "external" || releases != 0 {
		t.Fatalf("rollback clobbered external edit: %v %q", err, w.text())
	}
	if err := Recover(ctx, saved); err == nil || w.text() != "external" {
		t.Fatal("recovery clobbered external edit")
	}
	w.set("changed")
	for _, mutate := range []func(*Receipt){
		func(r *Receipt) { r.ProcessStart++ }, func(r *Receipt) { r.PID++ }, func(r *Receipt) { r.HWND = 0 }, func(r *Receipt) { r.Before = nil }, func(r *Receipt) { r.Action = "invoke" }, func(r *Receipt) { r.Node = "w12~1" },
	} {
		bad := saved
		mutate(&bad)
		if err := Recover(ctx, bad); err == nil || w.text() != "changed" {
			t.Fatalf("recovered invalid receipt %+v", bad)
		}
	}
	cancelled, stop := context.WithCancel(ctx)
	stop()
	if err := Recover(cancelled, saved); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for range 2 {
		if err := Recover(ctx, saved); err != nil || w.text() != "before π" {
			t.Fatalf("recovery: %v %q", err, w.text())
		}
	}
	if err := p.Close(); err != nil || releases != 1 {
		t.Fatalf("close after recovery: %v %d", err, releases)
	}
	saved.HWND = ^uintptr(0)
	if err := Recover(ctx, saved); err != nil {
		t.Fatalf("vanished target: %v", err)
	}
}

func TestJournalFailuresAndClose(t *testing.T) {
	w := testControls(t)
	failure := errors.New("journal is unavailable")
	var failClaim, failRelease bool
	var releases []string
	var external string
	p := w.open(t, &Journal{
		Claim: func(_ context.Context, r Receipt) error {
			if failClaim {
				return failure
			}
			if external != "" {
				w.set(external)
			}
			return nil
		},
		Release: func(_ context.Context, id string) error {
			if failRelease {
				return failure
			}
			releases = append(releases, id)
			return nil
		},
	})
	set := func(v string) (graph.Effect, error) {
		value, _ := json.Marshal(v)
		return p.Write(t.Context(), graph.Write{Cell: graph.CellRef{Node: w.ids["edit"], Name: "value"}, Value: value})
	}
	failClaim = true
	if _, err := set("blocked"); !errors.Is(err, failure) || w.text() != "before π" {
		t.Fatal(err)
	}
	failClaim = false
	external = "during claim"
	if _, err := set("blocked"); err == nil || w.text() != external {
		t.Fatalf("edit during claim: %v", err)
	}
	external = ""
	w.set("before π")
	effect, err := set("retry")
	if err != nil {
		t.Fatal(err)
	}
	failRelease = true
	if err := p.Rollback(t.Context(), effect.UndoID); !errors.Is(err, failure) || w.text() != "before π" {
		t.Fatalf("release failure: %v", err)
	}
	failRelease = false
	if err := p.Rollback(t.Context(), effect.UndoID); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, v := range []string{"A", "A", "B", "C", ""} {
		r, err := set(v)
		if err != nil || w.text() != v {
			t.Fatalf("write %q: %s %v", v, w.text(), err)
		}
		want = append(want, r.UndoID)
	}
	if err := p.Rollback(t.Context(), want[0]); err == nil {
		t.Error("removed an earlier write out of order")
	}
	wraps := len(releases)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := p.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	slices.Reverse(want)
	if !slices.Equal(want, releases[wraps:]) || w.text() != "before π" {
		t.Fatalf("close order %v want %v, text %q", releases[wraps:], want, w.text())
	}
}

func resources(t *testing.T) [3]uint32 {
	t.Helper()
	proc, _ := syscall.GetCurrentProcess()
	var handles uint32
	get := syscall.NewLazyDLL("kernel32.dll").NewProc("GetProcessHandleCount")
	if ok, _, err := get.Call(uintptr(proc), uintptr(unsafe.Pointer(&handles))); ok == 0 {
		t.Fatal(err)
	}
	gui := user.NewProc("GetGuiResources")
	gdi, _, _ := gui.Call(uintptr(proc), 0)
	windows, _, _ := gui.Call(uintptr(proc), 1)
	return [3]uint32{handles, uint32(gdi), uint32(windows)}
}

func TestPatternResources(t *testing.T) {
	w := testControls(t)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	var a apartment
	if err := a.open(false); err != nil {
		t.Fatal(err)
	}
	defer a.close()
	one := func(hwnd uintptr, spec *pattern) {
		root, err := a.root(hwnd)
		if err != nil {
			t.Fatal(err)
		}
		p, err := root.pattern(spec)
		if err != nil {
			root.release()
			t.Fatal(err)
		}
		if n := p.release(); n != 0 {
			t.Errorf("pattern %d left %d references", spec.id, n)
		}
		if n := root.release(); n != 0 {
			t.Errorf("element left %d references", n)
		}
	}
	run := func() {
		one(w.edit, &valuePattern)
		one(w.check, &togglePattern)
		one(w.button, &invokePattern)
		one(w.list, &selectionPattern)
		if _, err := processStart(uint32(os.Getpid())); err != nil {
			t.Fatal(err)
		}
	}
	// Windows RPC may retain one worker during a batch. A leaked handle
	// would grow in every batch, even after the worker pool warms up.
	var samples [4][3]uint32
	for i := range samples {
		for range 24 {
			run()
		}
		samples[i] = resources(t)
	}
	t.Logf("process, GDI, USER handles at 96-pattern intervals: %v", samples)
	for k := range samples[0] {
		growth := true
		for i := 1; i < len(samples); i++ {
			growth = growth && samples[i][k] > samples[i-1][k]
		}
		if growth || samples[len(samples)-1][k] > samples[0][k]+12 {
			t.Errorf("native resources grew across batches: %v", samples)
		}
	}
}

func TestSelectionAndCancellation(t *testing.T) {
	ctx := t.Context()
	w := testControls(t)
	var cancel context.CancelFunc
	var released int
	p := w.open(t, &Journal{Claim: func(context.Context, Receipt) error {
		if cancel != nil {
			cancel()
		}
		return nil
	},
		Release: func(context.Context, string) error { released++; return nil }})
	empty := w.invoke(t, p, "Alpha", "remove-from-selection")
	first := w.invoke(t, p, "Gamma", "select")
	for _, r := range []graph.Effect{first, empty} {
		if err := p.Rollback(ctx, r.UndoID); err != nil {
			t.Fatal(err)
		}
	}
	if string(w.read(t, p, "Alpha", "selected").Value) != "true" {
		t.Fatal("initial selection not restored")
	}
	var call context.Context
	call, cancel = context.WithCancel(ctx)
	defer cancel()
	if _, err := p.Invoke(call, graph.Action{Node: w.ids["check"], Name: "toggle"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("journal cancellation: %v", err)
	}
	if got := w.read(t, p, "check", "toggle"); string(got.Value) != "0" || released != 3 {
		t.Fatalf("canceled toggle: %s, %d releases", got.Value, released)
	}
}

func TestObservationBounds(t *testing.T) {
	ctx := t.Context()
	w := testControls(t)
	p, err := New(ctx, Options{HWND: w.root, Limit: 4096})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	for _, filter := range []graph.Subscription{{Topics: []string{"other"}}, {Cells: make([]graph.CellRef, 4097)}, {Selector: graph.Selector{CSS: "["}}} {
		if _, err := p.Subscribe(ctx, filter); err == nil {
			t.Fatal("invalid subscription accepted")
		}
	}
	var streams []<-chan graph.Event
	for range 2 {
		ch, err := p.Subscribe(ctx, graph.Subscription{Selector: graph.Selector{Attributes: graph.AttributeMap{"enabled": json.RawMessage("true")}}})
		if err != nil {
			t.Fatal(err)
		}
		streams = append(streams, ch)
	}
	if _, err := p.Subscribe(ctx, graph.Subscription{}); err == nil {
		t.Fatal("subscription capacity ignored")
	}
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	for _, ch := range streams {
		if _, open := <-ch; open {
			t.Fatal("subscription survived close")
		}
	}
	watcher := watch{ctx: ctx, events: make(chan graph.Event, 1)}
	first := []graph.Node{{ID: "first", Revision: 1}}
	if _, err := watcher.update(first, 1); err != nil {
		t.Fatal(err)
	}
	if !watcher.emit(first, 2) || len(watcher.events) != 0 {
		t.Fatal("unchanged nodes emitted")
	}
	if !watcher.emit([]graph.Node{{ID: "second", Revision: 3}}, 3) {
		t.Fatal("new nodes not emitted")
	}
	if watcher.emit(nil, 4) {
		t.Fatal("slow subscriber retained")
	}
	e := <-watcher.events
	if len(e.Diff.Added) != 1 || len(e.Diff.Removed) != 1 || e.Diff.Removed[0] != "first" {
		t.Fatalf("diff: %+v", e.Diff)
	}
}

func TestRefuseStaleOwnerAndReceipt(t *testing.T) {
	w := testControls(t)
	ctx := t.Context()
	c := controls{opts: Options{PID: uint32(os.Getpid()), HWND: w.root, Depth: 2, Limit: 64, ReadValues: true, AllowWrite: true}}
	if _, err := c.snapshot(ctx, ctx, ""); err == nil {
		t.Fatal("stale snapshot allowed")
	}
	if _, err := c.bind(ctx, w.root, "1", "toggle"); err == nil {
		t.Fatal("stale mutation allowed")
	}
	if _, err := processStart(^uint32(0)); err == nil {
		t.Fatal("found invalid PID")
	}
	var err error
	if c.started, err = processStart(c.opts.PID); err != nil {
		t.Fatal(err)
	}
	if _, err := c.bind(ctx, w.button, "1", "toggle"); err == nil {
		t.Fatal("changed target HWND accepted")
	}
	canceled, stop := context.WithCancel(ctx)
	stop()
	if _, err := c.change(canceled, mutation{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := c.walk(canceled, ctx, c.opts, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := c.walk(ctx, canceled, c.opts, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if p, err := New(ctx, Options{PID: ^uint32(0), AllowWrite: true}); err == nil {
		p.Close()
		t.Fatal("missing owner accepted")
	}
}

func TestRollbackPreservesEditsOnClose(t *testing.T) {
	ctx := t.Context()
	w := testControls(t)
	probe := w.open(t, nil)
	if err := probe.Close(); err != nil {
		t.Fatal(err)
	}
	p, err := New(ctx, Options{HWND: w.root, AllowWrite: true})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	_, err = p.Invoke(ctx, graph.Action{Node: w.ids["edit"], Name: "set-value", Args: json.RawMessage(`"changed"`)})
	if err != nil {
		t.Fatal(err)
	}
	w.set("new external edit")
	if err := p.Close(); err == nil || w.text() != "new external edit" {
		t.Fatalf("close lost a user edit: %v", err)
	}
}

func TestFocusedReadKeepsUnrelatedRevisions(t *testing.T) {
	w := testControls(t)
	p := w.open(t, nil)
	ctx := t.Context()
	edit := w.read(t, p, "edit", "value")
	id := w.ids["check"]
	nodes, err := p.snapshot(ctx, nil, id)
	if err != nil || len(nodes) != 1 || nodes[0].ID != id {
		t.Fatalf("focused snapshot: %v %v", nodes, err)
	}
	if _, err = p.Read(ctx, graph.CellRef{Node: "missing", Name: "value"}); err == nil {
		t.Fatal("missing node returned an old cell")
	}
	if got := w.read(t, p, "edit", "value"); got.Revision != edit.Revision {
		t.Fatal("unrelated lookup invalidated a compare-and-swap")
	}
	change := graph.Write{Cell: graph.CellRef{Node: w.ids["edit"], Name: "value"}, Expected: &edit.Revision, Value: []byte(`"stale"`)}
	w.set("typed locally")
	if _, err := p.Write(ctx, change); err == nil || w.text() != "typed locally" {
		t.Fatal("overwrote a newer local edit")
	}
}
