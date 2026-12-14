package audio

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sync"
	"testing"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/vdp"
)

type simulated struct {
	sessions          []session
	sampleErr, setErr error
	closed            bool
}

func (m *simulated) sample() ([]session, error) { return slices.Clone(m.sessions), m.sampleErr }
func (m *simulated) set(ref graph.CellRef, before, after uint32) error {
	if m.setErr != nil {
		return m.setErr
	}
	for i := range m.sessions {
		s := &m.sessions[i]
		if s.id != ref.Node {
			continue
		}
		if s.bits(ref.Name) != before {
			return errConflict
		}
		if ref.Name == "volume" {
			s.volume = math.Float32frombits(after)
		} else {
			s.mute = after != 0
		}
		return nil
	}
	return errConflict
}
func (m *simulated) close() { m.closed = true }

func simulation(t *testing.T, cfg Config) (*Provider, *simulated) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "LOCALAPPDATA", "XDG_CONFIG_HOME"} {
		t.Setenv(key, dir)
	}
	m := &simulated{sessions: []session{
		{id: "first", pid: 73, name: "First", volume: .75, peak: .25},
		{id: "second", pid: 73, name: "Second", volume: .4, shared: true},
		{id: "other", pid: 74, name: "Other", volume: .1},
	}}
	p, err := start(cfg, func(uint32) (mixer, error) { return m, nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { p.Close() })
	return p, m
}

func setOnThread(t *testing.T, p *Provider, change func()) {
	t.Helper()
	if err := p.call(t.Context(), func() error { change(); return nil }); err != nil {
		t.Fatal(err)
	}
}

var (
	writable = Config{PID: 73, AllowWrite: true, Interval: 20 * time.Millisecond}
	volume   = graph.CellRef{Node: "first", Name: "volume"}
	mute     = graph.CellRef{Node: "first", Name: "mute"}
)

func nextEvent(t *testing.T, ch <-chan graph.Event) graph.Event {
	t.Helper()
	select {
	case e, ok := <-ch:
		if !ok {
			t.Fatal("closed early")
		}
		return e
	case <-time.After(2 * time.Second):
		t.Fatal("missing event")
	}
	return graph.Event{}
}

func TestVDPAudio(t *testing.T) {
	p, m := simulation(t, writable)
	h, err := vdp.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	pipe := vdp.PipePrefix + h.Session
	done := make(chan error, 1)
	go func() { done <- vdp.ServePipe(ctx, pipe, h, p, []vdp.Capability{{Name: vdp.MethodWrite, Version: 1}}) }()
	c, err := vdp.DialPipe(ctx, pipe, h)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.ID() != "audio" || c.Kind() != graph.VDP || len(c.Welcome().Capabilities) != 1 {
		t.Fatal(c.Welcome())
	}
	nodes, err := c.Query(ctx, graph.Selector{CSS: "audio-session[pid=73]"})
	if err != nil || len(nodes) != 2 || len(nodes[0].Cells) != 5 || nodes[0].ID != "first" || !nodes[0].Cells[3].Writable || nodes[1].Cells[4].Writable {
		t.Fatal(nodes, err)
	}
	cell, err := c.Read(ctx, volume)
	if err != nil || string(cell.Value) != "0.75" {
		t.Fatal(cell, err)
	}
	events, err := c.Subscribe(ctx, graph.Subscription{Topics: []string{"audio.*"}, Selector: graph.Selector{CSS: "#first"}})
	if err != nil {
		t.Fatal(err)
	}
	setOnThread(t, p, func() { m.sessions[0].peak = .7 })
	e := nextEvent(t, events)
	if e.Topic != "audio.threshold" || e.Node != "first" || e.Cell != "peak" || !json.Valid(e.Data) {
		t.Fatal(e)
	}
	first, err := c.Write(ctx, graph.Write{Cell: volume, Value: raw(.2), Expected: &cell.Revision})
	if err != nil || first.UndoID == "" || string(first.Value) != "0.2" {
		t.Fatal(first, err)
	}
	if e := nextEvent(t, events); e.Topic != "audio.volume" || string(e.Data) != "0.2" {
		t.Fatal(e)
	}
	if _, err := c.Write(ctx, graph.Write{Cell: volume, Value: raw(.4), Expected: &cell.Revision}); err == nil {
		t.Fatal("stale revision accepted")
	}
	second, err := c.Write(ctx, graph.Write{Cell: mute, Value: raw(true)})
	if err != nil || second.UndoID == "" {
		t.Fatal(second, err)
	}
	if e := nextEvent(t, events); e.Topic != "audio.mute" || string(e.Data) != "true" {
		t.Fatal(e)
	}
	if err := c.Rollback(ctx, first.UndoID); err != nil {
		t.Fatal(err)
	}
	if cell, err := c.Read(ctx, volume); err != nil || string(cell.Value) != "0.75" {
		t.Fatal(cell, err)
	}
	if err := c.Rollback(ctx, first.UndoID); err == nil {
		t.Fatal("double rollback accepted")
	}
	if _, err := c.Invoke(ctx, graph.Action{Node: "first", Name: "anything"}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !m.closed || m.sessions[0].mute || m.sessions[0].volume != .75 {
		t.Fatal("VDP close failed to restore controls")
	}
}

func TestBoundsAndAuthorization(t *testing.T) {
	for _, c := range []Config{{AllowWrite: true}, {Interval: 19 * time.Millisecond}, {Interval: 11 * time.Second}, {Threshold: -1}, {Threshold: 1.001}, {Threshold: math.NaN()}} {
		if _, err := start(c, func(uint32) (mixer, error) { t.Error("opened invalid configuration"); return nil, errConflict }); err == nil {
			t.Fatal(c)
		}
	}
	bad := errors.New("no device")
	if _, err := start(Config{}, func(uint32) (mixer, error) { return nil, bad }); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	ctx := t.Context()
	p, _ := simulation(t, Config{})
	if _, err := p.Write(ctx, graph.Write{Cell: volume, Value: raw(.5)}); !errors.Is(err, graph.ErrUnsupported) {
		t.Fatal("expected unsupported read-only write", err)
	}
	if nodes, err := p.Query(ctx, graph.Selector{}); err != nil || len(nodes) != 3 || nodes[0].Cells[3].Writable {
		t.Fatal(nodes, err)
	}
	p, m := simulation(t, writable)
	for _, test := range []struct {
		ref   graph.CellRef
		value string
	}{
		{volume, "-0.01"}, {volume, "1.001"}, {volume, "null"}, {volume, "NaN"}, {volume, "1e2000"}, {volume, "\"0.5\""}, {mute, "1"}, {mute, "null"}, {mute, "[]"},
		{graph.CellRef{Node: "first", Name: "peak"}, "0.1"}, {graph.CellRef{Node: "second", Name: "mute"}, "true"}, {graph.CellRef{Node: "other", Name: "volume"}, "0.9"},
	} {
		if effect, err := p.Write(ctx, graph.Write{Cell: test.ref, Value: json.RawMessage(test.value)}); err == nil || effect.UndoID != "" {
			t.Fatal(test, effect, err)
		}
	}
	if _, err := p.Read(ctx, graph.CellRef{Node: "first", Name: "bogus"}); err == nil {
		t.Fatal("unknown cell")
	}
	if _, err := p.Subscribe(ctx, graph.Subscription{Selector: graph.Selector{CSS: "["}}); err == nil {
		t.Fatal("accepted invalid selector")
	}
	if err := p.Rollback(ctx, "unknown"); err == nil {
		t.Fatal("unknown receipt")
	}
	setOnThread(t, p, func() { m.setErr = bad })
	if _, err := p.Write(ctx, graph.Write{Cell: mute, Value: raw(true)}); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	setOnThread(t, p, func() { m.sampleErr = bad })
	if _, err := p.Query(ctx, graph.Selector{}); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	if _, err := p.Read(ctx, volume); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	if _, err := p.Write(ctx, graph.Write{Cell: volume, Value: raw(.2)}); !errors.Is(err, bad) {
		t.Fatal(err)
	}
	if _, err := p.Subscribe(ctx, graph.Subscription{}); !errors.Is(err, bad) {
		t.Fatal(err)
	}
}

func TestConflictAndReverseRestore(t *testing.T) {
	p, m := simulation(t, writable)
	ctx := t.Context()
	write := func(ref graph.CellRef, value any) string {
		t.Helper()
		e, err := p.Write(ctx, graph.Write{Cell: ref, Value: raw(value)})
		if err != nil || e.UndoID == "" {
			t.Fatal(e, err)
		}
		return e.UndoID
	}
	first := write(volume, .4)
	last := write(volume, .2)
	write(mute, true)
	write(mute, false)
	write(mute, false)
	if err := p.Rollback(ctx, first); err == nil {
		t.Fatal("accepted out-of-order receipt")
	}
	if err := p.Rollback(ctx, last); err != nil {
		t.Fatal(err)
	}
	setOnThread(t, p, func() { m.sessions[0].volume = .7 })
	if err := p.Rollback(ctx, first); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	if _, err := p.Write(ctx, graph.Write{Cell: volume, Value: raw(.3)}); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	if err := p.Close(); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	if m.sessions[0].volume != .7 || m.sessions[0].mute {
		t.Fatal(m.sessions)
	}
}

func TestSubscriptionFiltersAndClose(t *testing.T) {
	p, m := simulation(t, writable)
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	filter := graph.Subscription{
		Selector: graph.Selector{Attributes: graph.AttributeMap{"pid": raw(73)}},
		Cells:    []graph.CellRef{{Node: "first", Name: "peak"}}, Topics: []string{"audio.threshold"},
	}
	e, err := p.Subscribe(ctx, filter)
	if err != nil {
		t.Fatal(err)
	}
	filter.Selector.Attributes["pid"][0] = '1'
	filter.Cells[0].Name = "mute"
	filter.Topics[0] = "other"
	quiet, err := p.Subscribe(ctx, graph.Subscription{Selector: graph.Selector{CSS: "#second"}})
	if err != nil {
		t.Fatal(err)
	}
	unrelated, err := p.Subscribe(ctx, graph.Subscription{Topics: []string{"audio.unrelated"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []float32{.5, .8, .1} {
		setOnThread(t, p, func() { m.sessions[0].peak = v; m.sessions[0].mute = !m.sessions[0].mute })
		if _, err := p.Query(ctx, graph.Selector{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, expected := range []bool{true, false} {
		event := nextEvent(t, e)
		var data struct {
			Above bool
			PID   int
		}
		if json.Unmarshal(event.Data, &data) != nil || data.Above != expected || data.PID != 73 {
			t.Fatal(event)
		}
	}
	stop()
	for _, ch := range []<-chan graph.Event{e, quiet, unrelated} {
		select {
		case event, open := <-ch:
			if open {
				t.Fatal("unexpected event", event)
			}
		case <-time.After(time.Second):
			t.Fatal("subscription leaked")
		}
	}
	if _, err := p.Query(ctx, graph.Selector{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	ch, err := p.Subscribe(t.Context(), graph.Subscription{})
	if err != nil {
		t.Fatal(err)
	}
	setOnThread(t, p, func() { m.sampleErr = errors.New("unplugged") })
	select {
	case _, ok := <-ch:
		if ok {
			t.Fatal("bad sample emitted")
		}
	case <-time.After(time.Second):
		t.Fatal("broken stream left open")
	}
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			if err := p.Close(); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if _, err := p.Query(t.Context(), graph.Selector{}); !errors.Is(err, graph.ErrClosed) {
		t.Fatal(err)
	}
}

func TestOwnedAudioRecovery(t *testing.T) {
	t.Setenv("VOODOO_VDP_OWNED", "1")
	p, m := simulation(t, writable)
	ctx := t.Context()
	wal := journal.Default()
	ref := graph.CellRef{Node: "0123456789abcdef0123456789abcdef", Name: "volume"}
	setOnThread(t, p, func() { m.sessions[0].id = ref.Node })
	pending := func(n int) []journal.ResourceClaim {
		t.Helper()
		rows, err := wal.Pending(ctx)
		if err != nil || len(rows) != n {
			t.Fatalf("pending claims %d, want %d: %v", len(rows), n, err)
		}
		for _, row := range rows {
			if row.Kind != "audio" {
				t.Fatal(row)
			}
		}
		return rows
	}
	write := func(value float32) graph.Effect {
		t.Helper()
		e, err := p.Write(ctx, graph.Write{Cell: ref, Value: raw(value)})
		if err != nil {
			t.Fatal(err)
		}
		return e
	}
	e := write(.1)
	if pending(1)[0].ID != e.UndoID {
		t.Fatal("receipt mismatch")
	}
	if err := p.Rollback(ctx, e.UndoID); err != nil {
		t.Fatal(err)
	}
	pending(0)
	setOnThread(t, p, func() { m.setErr = errConflict })
	if _, err := p.Write(ctx, graph.Write{Cell: ref, Value: raw(.5)}); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	pending(0)
	setOnThread(t, p, func() { m.setErr = nil })
	write(.5)
	write(.25)
	rows := pending(2)
	// The original driver's backend is gone before it can restore.
	setOnThread(t, p, func() { m.setErr = errConflict })
	if err := p.Close(); err == nil {
		t.Fatal("failed restore not reported")
	}
	pending(2)
	reopened := &simulated{sessions: slices.Clone(m.sessions)}
	init := func(pid uint32) (mixer, error) {
		if pid != 73 {
			t.Error("foreign PID")
			return nil, errConflict
		}
		return reopened, nil
	}
	wal.Restore = func(ctx context.Context, c journal.ResourceClaim) error { return recoverWith(ctx, c.Receipt, init) }
	reopened.sessions[0].volume = .8
	if err := recoverWith(ctx, rows[1].Receipt, init); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	if reopened.sessions[0].volume != .8 {
		t.Fatal("overwrote external change")
	}
	reopened.sessions[0].shared = true
	if err := recoverWith(ctx, rows[1].Receipt, init); err == nil {
		t.Fatal("recovered a shared session")
	}
	reopened.sessions[0].shared = false
	reopened.sessions[0].volume = .25
	report, err := wal.Recover(ctx)
	if err != nil || len(report.Recovered) != 2 || reopened.sessions[0].volume != .75 {
		t.Fatal(report, err, reopened.sessions)
	}
	pending(0)
	if err := recoverWith(ctx, rows[0].Receipt, init); err != nil {
		t.Fatal(err)
	}
	report, err = wal.Recover(ctx)
	if err != nil || len(report.Recovered) != 0 {
		t.Fatal(report, err)
	}
}

func TestRejectMalformedReceipts(t *testing.T) {
	r := receipt{PID: 73, Ref: graph.CellRef{Node: "0123456789abcdef0123456789abcdef", Name: "mute"}, Before: 0, After: 1}
	noOpen := func(uint32) (mixer, error) { t.Error("unexpected access"); return nil, errConflict }
	for _, patch := range []func(*receipt){
		func(r *receipt) { r.PID = 0 },
		func(r *receipt) { r.Ref.Name = "pid" },
		func(r *receipt) { r.Ref.Node = "short" },
		func(r *receipt) { r.Ref.Node = "g123456789abcdef0123456789abcdef" },
		func(r *receipt) { r.After = 2 },
		func(r *receipt) { r.Ref.Name = "volume"; r.Before = math.Float32bits(2) },
	} {
		test := r
		patch(&test)
		if err := recoverWith(t.Context(), raw(test), noOpen); err == nil {
			t.Fatal(test)
		}
	}
	if err := Recover(t.Context(), json.RawMessage("{")); err == nil {
		t.Fatal("malformed receipt accepted")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := recoverWith(ctx, raw(r), noOpen); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := recoverWith(t.Context(), raw(r), func(uint32) (mixer, error) { return nil, errConflict }); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
	if err := recoverWith(t.Context(), raw(r), func(uint32) (mixer, error) { return &simulated{sampleErr: errConflict}, nil }); !errors.Is(err, errConflict) {
		t.Fatal(err)
	}
}

func TestSlowConsumerAndSubscriptionBound(t *testing.T) {
	p, m := simulation(t, writable)
	ctx := t.Context()
	var slow <-chan graph.Event
	for range 64 {
		ch, err := p.Subscribe(ctx, graph.Subscription{})
		if err != nil {
			t.Fatal(err)
		}
		slow = ch
	}
	if _, err := p.Subscribe(ctx, graph.Subscription{}); err == nil {
		t.Fatal("unbounded subscriptions")
	}
	for range 17 {
		setOnThread(t, p, func() { m.sessions[0].mute = !m.sessions[0].mute })
		if _, err := p.Read(ctx, mute); err != nil {
			t.Fatal(err)
		}
	}
	for range 16 {
		nextEvent(t, slow)
	}
	select {
	case _, ok := <-slow:
		if ok {
			t.Fatal("slow channel did not close")
		}
	case <-time.After(time.Second):
		t.Fatal("blocked producer")
	}
}
