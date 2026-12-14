//go:build windows

package audit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"voodoo/internal/branch"
	"voodoo/internal/diff"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	rt "voodoo/internal/runtime"
	"voodoo/internal/trace"
	"voodoo/internal/uia"
	"voodoo/internal/vdp"
	"voodoo/internal/watch"
)

var (
	soakKernel32       = syscall.NewLazyDLL("kernel32.dll")
	soakGetHandleCount = soakKernel32.NewProc("GetProcessHandleCount")
	soakUser32         = syscall.NewLazyDLL("user32.dll")
	soakGetGuiRes      = soakUser32.NewProc("GetGuiResources")
)

type soakSample struct {
	elapsed     time.Duration
	cycles      int
	heapKiB     uint64
	heapObjects uint64
	goroutines  int
	handles     uint32
	gdi         uint32
	user        uint32
}

func sampleResources(t *testing.T, elapsed time.Duration, cycles int) soakSample {
	t.Helper()
	runtime.GC()
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)
	h, err := syscall.GetCurrentProcess()
	if err != nil {
		t.Fatal(err)
	}
	var handles uint32
	if ok, _, err := soakGetHandleCount.Call(uintptr(h), uintptr(unsafe.Pointer(&handles))); ok == 0 {
		t.Fatal(err)
	}
	gdi, _, _ := soakGetGuiRes.Call(uintptr(h), 0)
	user, _, _ := soakGetGuiRes.Call(uintptr(h), 1)
	return soakSample{
		elapsed:     elapsed,
		cycles:      cycles,
		heapKiB:     ms.HeapAlloc / 1024,
		heapObjects: ms.HeapObjects,
		goroutines:  runtime.NumGoroutine(),
		handles:     handles,
		gdi:         uint32(gdi),
		user:        uint32(user),
	}
}

type soakVDPProvider struct {
	mu       sync.Mutex
	val      int64
	rev      uint64
	receipts map[string]int64
}

func (*soakVDPProvider) ID() string               { return "soak-vdp" }
func (*soakVDPProvider) Kind() graph.ProviderKind { return graph.VDP }

func (p *soakVDPProvider) cell() graph.StateCell {
	return graph.StateCell{Name: "count", Value: strconv.AppendInt(nil, p.val, 10), Writable: true, Revision: p.rev}
}

func (p *soakVDPProvider) Query(_ context.Context, s graph.Selector) ([]graph.Node, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return graph.Filter([]graph.Node{{
		ID: "state/counter", Provider: p.ID(), Kind: graph.VDP, Role: "counter", Name: "Counter",
		Cells: []graph.StateCell{p.cell()}, Revision: p.rev,
	}}, s)
}

func (p *soakVDPProvider) Read(_ context.Context, ref graph.CellRef) (graph.StateCell, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if ref.Node != "state/counter" || ref.Name != "count" {
		return graph.StateCell{}, errors.New("unknown cell")
	}
	return p.cell(), nil
}

func (p *soakVDPProvider) Write(_ context.Context, w graph.Write) (graph.Effect, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var n int64
	if w.Cell.Node != "state/counter" || w.Cell.Name != "count" || json.Unmarshal(w.Value, &n) != nil {
		return graph.Effect{}, errors.New("invalid write")
	}
	p.rev++
	id := fmt.Sprintf("soak/%d", p.rev)
	p.receipts[id] = p.val
	p.val = n
	return graph.Effect{Value: p.cell().Value, UndoID: id}, nil
}

func (p *soakVDPProvider) Invoke(context.Context, graph.Action) (graph.Effect, error) {
	return graph.Effect{}, graph.ErrUnsupported
}

func (p *soakVDPProvider) Rollback(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	prev, ok := p.receipts[id]
	if !ok {
		return errors.New("unknown receipt")
	}
	p.val = prev
	p.rev++
	delete(p.receipts, id)
	return nil
}

func (*soakVDPProvider) Subscribe(context.Context, graph.Subscription) (<-chan graph.Event, error) {
	return nil, graph.ErrUnsupported
}

func (p *soakVDPProvider) Close() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.val != 0 || len(p.receipts) != 0 {
		return fmt.Errorf("soak vdp leaked state: val=%d receipts=%d", p.val, len(p.receipts))
	}
	return nil
}

func runSoakCycle(t *testing.T, ctx context.Context, rootDir string, cycle int) {
	t.Helper()

	// 1. Mod stacking + middle-mod removal + bus burst into causal trace.
	rec, err := trace.New("soak", trace.TraceFilter{Capacity: 128})
	if err != nil {
		t.Fatal(err)
	}
	var busCount atomic.Int32
	stack := rt.New(ctx, rt.Host{
		Publish: func(_ context.Context, topic string, data json.RawMessage) error {
			busCount.Add(1)
			rec.Record(trace.TraceEvent{At: time.Now().UTC(), Source: "bus", Topic: topic, Data: data})
			return nil
		},
	})
	mods := []struct {
		id  string
		pri int32
		tag byte
	}{
		{"s-a", -2, 'A'},
		{"s-b", -1, 'B'},
		{"s-mid", 0, 'M'},
		{"s-d", 1, 'D'},
		{"s-e", 2, 'E'},
	}
	for _, m := range mods {
		tag := m.tag
		manifest := rt.Manifest{
			Mod: rt.ModMeta{ID: m.id, Priority: m.pri, Schema: 3, Capabilities: []string{"dom", "bus"}},
			Rules: []rt.Rule{{
				Name:    "echo",
				Trigger: "bus.soak.ping",
				Action:  "bus.publish",
				Args:    `{"topic":"soak.pong"}`,
			}},
		}
		if err := stack.Install(ctx, manifest, rt.Hook{
			Target: "pipe",
			Transform: func(_ context.Context, b []byte) ([]byte, error) {
				return append(b, tag), nil
			},
		}); err != nil {
			t.Fatalf("install %s: %v", m.id, err)
		}
	}
	if got, err := stack.Transform(ctx, "pipe", nil); err != nil || string(got) != "ABMDE" {
		t.Fatalf("stack transform got %q: %v", got, err)
	}
	if err := stack.UndoMod("s-mid"); err != nil {
		t.Fatal(err)
	}
	if got, err := stack.Transform(ctx, "pipe", nil); err != nil || string(got) != "ABDE" {
		t.Fatalf("middle removal got %q: %v", got, err)
	}
	// Burst 32 events across the 5-rule stack into the trace recorder.
	for i := range 32 {
		payload := strconv.AppendInt(nil, int64(i), 10)
		if err := stack.Dispatch(ctx, graph.Event{Topic: "bus.soak.ping", Data: payload}); err != nil {
			t.Fatal(err)
		}
	}
	if snap := rec.Snapshot(); len(snap.Events) == 0 {
		t.Fatal("empty trace snapshot after burst")
	}
	if busCount.Load() == 0 {
		t.Fatal("no bus events published")
	}
	if err := rec.Close(); err != nil {
		t.Fatal(err)
	}
	if err := stack.Close(); err != nil {
		t.Fatal(err)
	}

	// 2. Branch fork, checkout, diff, and rewind.
	liveVal := json.RawMessage("1")
	dag, err := branch.New(ctx, branch.Hooks{
		Capture: func(context.Context) (diff.Snapshot, error) {
			return diff.Snapshot{diff.Globals: {"counter": liveVal}}, nil
		},
		Restore: func(_ context.Context, s diff.Snapshot) error {
			liveVal = s[diff.Globals]["counter"]
			return nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := dag.Fork(ctx, "exp"); err != nil {
		t.Fatal(err)
	}
	liveVal = json.RawMessage("2")
	if err := dag.Checkpoint(ctx); err != nil {
		t.Fatal(err)
	}
	if changes, err := dag.Diff("main", "exp"); err != nil || len(changes) != 1 {
		t.Fatalf("branch diff: %v %+v", err, changes)
	}
	if err := dag.Checkout(ctx, "main"); err != nil || string(liveVal) != "1" {
		t.Fatalf("checkout main: %v %s", err, liveVal)
	}
	if err := dag.Checkout(ctx, "exp"); err != nil || string(liveVal) != "2" {
		t.Fatalf("checkout exp: %v %s", err, liveVal)
	}
	if err := dag.Rewind(ctx); err != nil || string(liveVal) != "1" {
		t.Fatalf("rewind: %v %s", err, liveVal)
	}

	// 3. VDP Named Pipe reconnect, transactional write, and rollback.
	hello, err := vdp.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	pipe := vdp.PipePrefix + hello.Session
	prov := &soakVDPProvider{receipts: make(map[string]int64)}
	caps := []vdp.Capability{
		{Name: vdp.MethodQuery, Version: 1},
		{Name: vdp.MethodRead, Version: 1},
		{Name: vdp.MethodWrite, Version: 1},
		{Name: vdp.MethodRollback, Version: 1},
	}
	serveDone := make(chan error, 1)
	go func() {
		serveDone <- vdp.ServePipe(ctx, pipe, hello, prov, caps)
	}()
	client, err := vdp.DialPipe(ctx, pipe, hello)
	if err != nil {
		t.Fatalf("vdp dial pipe: %v", err)
	}
	if nodes, err := client.Query(ctx, graph.Selector{}); err != nil || len(nodes) != 1 {
		client.Close()
		t.Fatalf("vdp query: %v %+v", err, nodes)
	}
	eff, err := client.Write(ctx, graph.Write{Cell: graph.CellRef{Node: "state/counter", Name: "count"}, Value: json.RawMessage("7")})
	if err != nil {
		client.Close()
		t.Fatalf("vdp write: %v", err)
	}
	if err := client.Rollback(ctx, eff.UndoID); err != nil {
		client.Close()
		t.Fatalf("vdp rollback: %v", err)
	}
	if err := client.Close(); err != nil {
		t.Fatalf("vdp client close: %v", err)
	}
	if err := <-serveDone; err != nil {
		t.Fatalf("vdp serve pipe: %v", err)
	}

	// 4. WAL claim, release, and crash recovery.
	walDir := filepath.Join(rootDir, fmt.Sprintf("wal-%d", cycle))
	defer os.RemoveAll(walDir)
	f1 := filepath.Join(walDir, "orphan-a.tmp")
	f2 := filepath.Join(walDir, "keep-b.tmp")
	if err := os.MkdirAll(walDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f1, []byte("a"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f2, []byte("b"), 0600); err != nil {
		t.Fatal(err)
	}
	wal := journal.WALStore{Dir: walDir}
	id1, err := wal.TrackFile(ctx, "temp", f1)
	if err != nil {
		t.Fatal(err)
	}
	id2, err := wal.TrackFile(ctx, "temp", f2)
	if err != nil {
		t.Fatal(err)
	}
	if err := wal.Release(ctx, id2); err != nil {
		t.Fatal(err)
	}
	rep, err := wal.Recover(ctx)
	if err != nil || len(rep.Recovered) != 1 || rep.Recovered[0] != id1 || len(rep.Failed) != 0 {
		t.Fatalf("wal recover: %v %+v", err, rep)
	}

	// 5. Watch reattach lifecycle (attach -> target exit -> reattach -> remove -> stop).
	var inst atomic.Pointer[string]
	first := "p1"
	inst.Store(&first)
	notifyCh := make(chan watch.WatchState, 16)
	sup := watch.ReattachSupervisor{
		Probe: func(context.Context, watch.WatchRule) (string, error) {
			return *inst.Load(), nil
		},
		Apply: func(context.Context, watch.WatchRule, watch.Mod) error { return nil },
		Undo:  func(context.Context, watch.WatchRule, watch.Mod) error { return nil },
		Notify: func(e watch.WatchEvent) {
			select {
			case notifyCh <- e.State:
			default:
			}
		},
	}
	w, err := sup.Start(ctx, watch.WatchRule{
		Target: "soak:isolated",
		Mods:   []watch.Mod{{ID: "m1"}, {ID: "m2"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	waitWatch := func(status string, gen uint64) {
		t.Helper()
		deadline := time.After(4 * time.Second)
		for {
			st := w.State()
			if st.Status == status && st.Generation == gen {
				return
			}
			select {
			case <-notifyCh:
			case <-deadline:
				t.Fatalf("watch timeout waiting for %s#%d, got %+v", status, gen, w.State())
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		}
	}
	waitWatch("attached", 1)
	empty := ""
	inst.Store(&empty)
	waitWatch("waiting", 1)
	second := "p2"
	inst.Store(&second)
	waitWatch("attached", 2)
	if err := w.Remove(ctx, "m1"); err != nil {
		t.Fatal(err)
	}
	if err := w.Stop(); err != nil {
		t.Fatal(err)
	}

	// 6. UIA desktop query + teardown lifecycle.
	u, err := uia.New(ctx, uia.Options{})
	if err != nil {
		t.Fatal(err)
	}
	nodes, err := u.Query(ctx, graph.Selector{})
	closeErr := u.Close()
	if err != nil || len(nodes) != 1 || closeErr != nil {
		t.Fatalf("uia lifecycle: query=%v nodes=%d close=%v", err, len(nodes), closeErr)
	}
}

func TestEnduranceSoak60s(t *testing.T) {
	if os.Getenv("VOODOO_SOAK") != "1" {
		t.Skip("set VOODOO_SOAK=1 to run 60-second endurance soak")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 150*time.Second)
	defer cancel()
	rootDir := t.TempDir()

	cold := sampleResources(t, 0, 0)
	for i := range 16 {
		runSoakCycle(t, ctx, rootDir, i)
	}
	s0 := sampleResources(t, 0, 0)
	var s30 soakSample
	sampledMid := false

	start := time.Now()
	const duration = 60 * time.Second
	cycles := 0
	for time.Since(start) < duration {
		cycles++
		runSoakCycle(t, ctx, rootDir, 1000+cycles)
		if !sampledMid && time.Since(start) >= 30*time.Second {
			s30 = sampleResources(t, time.Since(start).Round(time.Millisecond), cycles)
			sampledMid = true
		}
	}
	s60 := sampleResources(t, time.Since(start).Round(time.Millisecond), cycles)

	t.Logf("SOAK cold   (0s, warmup):   heap=%d KiB objs=%d goroutines=%d handles=%d gdi=%d user=%d",
		cold.heapKiB, cold.heapObjects, cold.goroutines, cold.handles, cold.gdi, cold.user)
	t.Logf("SOAK t=0s   (%s, %d cycles): heap=%d KiB objs=%d goroutines=%d handles=%d gdi=%d user=%d",
		s0.elapsed, s0.cycles, s0.heapKiB, s0.heapObjects, s0.goroutines, s0.handles, s0.gdi, s0.user)
	t.Logf("SOAK t=30s  (%s, %d cycles): heap=%d KiB objs=%d goroutines=%d handles=%d gdi=%d user=%d",
		s30.elapsed, s30.cycles, s30.heapKiB, s30.heapObjects, s30.goroutines, s30.handles, s30.gdi, s30.user)
	t.Logf("SOAK t=60s  (%s, %d cycles): heap=%d KiB objs=%d goroutines=%d handles=%d gdi=%d user=%d",
		s60.elapsed, s60.cycles, s60.heapKiB, s60.heapObjects, s60.goroutines, s60.handles, s60.gdi, s60.user)

	if !sampledMid || cycles < 10 {
		t.Fatalf("insufficient soak progress: mid=%v cycles=%d", sampledMid, cycles)
	}
	if s60.goroutines > s0.goroutines+2 {
		t.Fatalf("goroutine leak: t=0s %d -> t=60s %d", s0.goroutines, s60.goroutines)
	}
	maxThreads := uint32(runtime.GOMAXPROCS(0))
	if s60.handles > s0.handles+3*maxThreads || s60.handles > s30.handles+8 {
		t.Fatalf("Win32 handle leak: t=0s %d -> t=30s %d -> t=60s %d", s0.handles, s30.handles, s60.handles)
	}
	if s60.gdi > s0.gdi || s60.user > s0.user+maxThreads || s60.user > s30.user+2 {
		t.Fatalf("GUI resource leak: gdi %d->%d->%d user %d->%d->%d", s0.gdi, s30.gdi, s60.gdi, s0.user, s30.user, s60.user)
	}
	if s60.heapKiB > s0.heapKiB*2+4096 {
		t.Fatalf("unbounded heap growth: t=0s %d KiB -> t=60s %d KiB", s0.heapKiB, s60.heapKiB)
	}
}
