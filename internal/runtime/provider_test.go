package runtime_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/modpkg"
	rt "voodoo/internal/runtime"
	"voodoo/internal/target"
)

// A file-backed state cell exercises the real rollback journal with
// reversible writes and disk snapshots independent of the stack's memory.
type document struct {
	path    string
	rev     uint64
	events  chan graph.Event
	closed  bool
	noToken bool
}

func (d *document) ID() string               { return "document" }
func (d *document) Kind() graph.ProviderKind { return graph.VDP }
func (d *document) Close() error             { d.closed = true; return nil }
func (d *document) Query(ctx context.Context, s graph.Selector) ([]graph.Node, error) {
	if s.CSS != "" && s.CSS != "article" {
		return nil, nil
	}
	return []graph.Node{{ID: "item", Kind: d.Kind(), Provider: d.ID(), Role: "document", Actions: []graph.ActionSpec{{Name: "clear", Reversible: true}}}}, ctx.Err()
}
func (d *document) Read(_ context.Context, ref graph.CellRef) (graph.StateCell, error) {
	if ref.Node != "item" || ref.Name != "label" {
		return graph.StateCell{}, os.ErrNotExist
	}
	data, err := os.ReadFile(d.path)
	return graph.StateCell{Name: "label", Value: data, Revision: d.rev, Writable: true}, err
}
func (d *document) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	c, err := d.Read(ctx, w.Cell)
	if err != nil {
		return graph.Effect{}, err
	}
	if w.Expected == nil || *w.Expected != c.Revision {
		return graph.Effect{}, errors.New("revision mismatch")
	}
	undo := strconv.FormatUint(d.rev, 10)
	if !d.noToken {
		if err = target.AtomicWriteFile(d.path+undo, c.Value, 0600); err != nil {
			return graph.Effect{}, err
		}
	} else {
		undo = ""
	}
	if err = target.AtomicWriteFile(d.path, w.Value, 0600); err != nil {
		return graph.Effect{}, err
	}
	d.rev++
	d.events <- graph.Event{Topic: "state.changed", Node: w.Cell.Node, Cell: w.Cell.Name, Data: w.Value}
	return graph.Effect{UndoID: undo}, nil
}
func (d *document) Invoke(ctx context.Context, a graph.Action) (graph.Effect, error) {
	if a.Name != "clear" {
		return graph.Effect{}, errors.ErrUnsupported
	}
	return d.Write(ctx, graph.Write{Cell: graph.CellRef{Node: a.Node, Name: "label"}, Value: json.RawMessage("null"), Expected: &d.rev})
}
func (d *document) Subscribe(ctx context.Context, _ graph.Subscription) (<-chan graph.Event, error) {
	return d.events, ctx.Err()
}
func (d *document) Rollback(_ context.Context, id string) error {
	if d.closed {
		return os.ErrClosed
	}
	if id != strconv.FormatUint(d.rev-1, 10) {
		return errors.New("rollback order")
	}
	// Match target.AtomicWriteFile's bounded wait for a Windows reader
	// that briefly denies delete sharing. Retry only this snapshot rename.
	const sharingViolation = syscall.Errno(32)
	for attempt := 0; ; attempt++ {
		err := os.Rename(d.path+id, d.path)
		if err == nil {
			break
		}
		if runtime.GOOS != "windows" || attempt == 3 || !(errors.Is(err, os.ErrPermission) || errors.Is(err, sharingViolation)) {
			return err
		}
		time.Sleep(15 * time.Millisecond)
	}
	d.rev--
	return nil
}

func TestConflictAndCompareRestore(t *testing.T) {
	d := &document{path: filepath.Join(t.TempDir(), "doc"), events: make(chan graph.Event, 8), noToken: true}
	const before = `"before"`
	set := func(v string) {
		t.Helper()
		if err := os.WriteFile(d.path, []byte(v), 0600); err != nil {
			t.Fatal(err)
		}
	}
	set(before)
	s := stack(t, rt.Host{Graph: d})
	m := manifest(t, "first", 0, `[rules.write]
trigger="apply"
action="graph.write"
args='{"node":"item","name":"label","value":"after"}'`)
	ctx := t.Context()
	if err := s.Install(ctx, m); err == nil {
		t.Fatal("missing VDP capability")
	}
	m.Mod.Capabilities = append(m.Mod.Capabilities, "vdp")
	if err := s.Install(ctx, m); err != nil {
		t.Fatal(err)
	}
	m.Mod.ID = "second"
	if err := s.Install(ctx, m); err == nil {
		t.Fatal("overlapping state write accepted")
	}
	set(`"intervening edit"`)
	if err := s.UndoMod("first"); err == nil || !s.Draining("first") {
		t.Fatal("clobbered external edit")
	}
	set(`"after"`)
	if err := s.UndoMod("first"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(d.path); err != nil || string(got) != before {
		t.Fatal(string(got), err)
	}
}

func TestDriverRulesAndGraphRestoration(t *testing.T) {
	ctx := t.Context()
	d := &document{path: filepath.Join(t.TempDir(), "doc"), events: make(chan graph.Event, 8)}
	if err := os.WriteFile(d.path, []byte(`"seed"`), 0600); err != nil {
		t.Fatal(err)
	}
	publications := make(chan string, 8)
	s := stack(t, rt.Host{
		Graph: d,
		Driver: func(_ context.Context, spec rt.DriverSpec) (graph.GraphProvider, error) {
			if spec.Name != "doc" {
				return nil, os.ErrNotExist
			}
			return d, nil
		},
		Publish: func(_ context.Context, topic string, b json.RawMessage) error {
			publications <- topic + "=" + string(b)
			return nil
		},
	})
	m, err := modpkg.ParseManifest([]byte(`[mod]
id="docs"
schema=3
capabilities=["graph","vdp","bus"]
[drivers.doc]
transport="stdio"
command="doc"
[rules.edit]
trigger="apply"
action="vdp.write"
selector="article"
args='{"driver":"doc","name":"label","value":"new"}'
[rules.notify]
trigger="cell:label"
predicate="data == 'new'"
action="bus.publish"
args='{"topic":"changed"}'
[rules.document]
trigger="graph.changed"
predicate="role == 'document'"
action="bus.publish"
args='{"topic":"seen","data":true}'
[rules.clear]
trigger="bus.clear"
action="graph.invoke"
args='{"node":"item","name":"clear"}'`))
	if err != nil {
		t.Fatal(err)
	}
	if err = s.Install(ctx, m); err != nil {
		t.Fatal(err)
	}
	check := func(want string) {
		t.Helper()
		b, err := os.ReadFile(d.path)
		if err != nil || string(b) != want {
			t.Fatalf("file %s, expected %s: %v", b, want, err)
		}
	}
	check(`"new"`)
	d.events <- graph.Event{Topic: "graph.changed", Diff: &graph.GraphDiff{Added: []graph.Node{{ID: "item", Role: "document"}}}}
	got := map[string]bool{}
	for range 2 {
		select {
		case item := <-publications:
			got[item] = true
		case <-time.After(2 * time.Second):
			t.Fatal("missing publication", got)
		}
	}
	if !got[`changed="new"`] || !got["seen=true"] {
		t.Fatal(got)
	}
	if err = s.Dispatch(ctx, graph.Event{Topic: "bus:clear"}); err != nil {
		t.Fatal(err)
	}
	check("null")
	if err = s.UndoMod("docs"); err != nil {
		t.Fatal(err)
	}
	check(`"seed"`)
	for _, receipt := range []string{"0", "1"} {
		if _, err := os.Stat(d.path + receipt); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("rollback did not consume snapshot %s: %v", receipt, err)
		}
	}
	if !d.closed || d.rev != 0 {
		t.Fatal("provider still active")
	}
}
