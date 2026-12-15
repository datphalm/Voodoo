package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"voodoo/internal/branch"
	"voodoo/internal/cdp"
	"voodoo/internal/coop"
	"voodoo/internal/diff"
	"voodoo/internal/expose"
	"voodoo/internal/graft"
	"voodoo/internal/graph"
	"voodoo/internal/layer"
	"voodoo/internal/modpkg"
	"voodoo/internal/relay"
	"voodoo/internal/replay"
	"voodoo/internal/runtime"
	"voodoo/internal/shader"
	"voodoo/internal/sidecar"
	"voodoo/internal/studio"
	"voodoo/internal/target"
	"voodoo/internal/trace"
	"voodoo/internal/uia"
	"voodoo/internal/vdp"
	"voodoo/internal/watch"
)

type host struct {
	sc       *sidecar.Server
	mu       sync.Mutex
	closed   bool
	work     map[string]*workspace
	watches  map[string]*watch.Watch
	clearing bool
	ctx      context.Context
	cancel   context.CancelFunc
	events   chan busMessage
	wg       sync.WaitGroup
	studio   atomic.Pointer[studio.Server]
}

type workspace struct {
	uiOpts        uia.Options
	uiGrant       string
	native        *Request
	commands      *commandFeed
	collaboration *coop.Session
	lastTrace     *trace.TraceSession
	shaderRules   int
	shaderPinned  bool
	writers       map[[2]uintptr]*uia.Provider
	recorder      atomic.Pointer[trace.Recorder]
	shader        *shader.ShaderInstrumentor
	claims        map[string]string
	host          *host
	id            string
	ctx           context.Context
	cancel        context.CancelFunc
	session       target.Session
	page          *cdp.Page
	pagePinned    bool
	graph         *graph.Registry
	mods          *runtime.Stack
	managed       *cdp.Managed
	packages      map[string]*installedPackage
	credentials   map[string]string
	installSource uintptr
	vdp           map[string]*vdp.Client
	driverMods    map[string]*driverMod // opaque handle to local installation, guarded by host.mu
	scanner       nativeScanner
	gateway       *expose.Server
	tape          *replay.Server
	room          *relay.Server
	bridge        *bridge
	overlay       *layer.Overlay
	mirror        *graft.Thumbnail
	history       *branch.DAG
	historyScope  Scope
	snapshots     map[string]diff.Snapshot
	references    map[[2]string]*modpkg.Reference
	owners        map[string]string
	eventMu       sync.Mutex
	sequence      uint64
	trace         []graph.Event
	listeners     map[chan graph.Event][]string
}

type busMessage struct {
	target string
	event  graph.Event
	depth  int
}
type busDepth struct{}

func newHost(sc *sidecar.Server) *host {
	ctx, cancel := context.WithCancel(context.Background())
	h := &host{sc: sc, ctx: ctx, cancel: cancel, work: make(map[string]*workspace), watches: make(map[string]*watch.Watch), events: make(chan busMessage, 128)}
	h.wg.Go(h.bus)
	return h
}

func New(sc *sidecar.Server) sidecar.Control {
	h := newHost(sc)
	return sidecar.Control{Run: h.run, Close: h.close, Event: func(topic, app string, data json.RawMessage) {
		if app == "" {
			app = "local"
		}
		h.enqueue(busMessage{target: app, event: graph.Event{Topic: topic, Data: data}})
	}}
}

func (h *host) enqueue(msg busMessage) bool {
	if len(msg.event.Data) > 1<<20 || len(msg.event.Topic) > 128 {
		return false
	}
	select {
	case h.events <- msg:
		return true
	default:
		return false
	}
}

func (h *host) bus() {
	for {
		select {
		case <-h.ctx.Done():
			return
		case msg := <-h.events:
			e := sidecar.SanitizeDriverEvent(msg.event)
			if s := h.studio.Load(); s != nil {
				s.Publish(studio.Event{Kind: "bus", Target: msg.target, Name: e.Topic, Data: e.Data})
			}
			h.mu.Lock()
			w := h.work[msg.target]
			if w == nil && msg.target != "local" {
				w = h.work[target.SessionKey(msg.target, true)]
			}
			h.mu.Unlock()
			if w == nil || w.ctx.Err() != nil {
				continue
			}
			e.Sequence = w.record(e)
			ctx, cancel := context.WithTimeout(context.WithValue(w.ctx, busDepth{}, msg.depth), 2*time.Second)
			e.Topic = "bus." + e.Topic
			err := w.mods.Dispatch(ctx, e)
			cancel()
			if err != nil && w.ctx.Err() == nil {
				w.report(err)
			}
		}
	}
}

func (w *workspace) report(err error) {
	if s := w.host.studio.Load(); s != nil {
		s.Publish(studio.Event{Kind: "bus", Target: w.id, Name: "runtime.error", Status: "error", Data: raw(err.Error())})
	}
}

func raw(v any) json.RawMessage { b, _ := json.Marshal(v); return b }

func (w *workspace) record(e graph.Event) uint64 {
	if rec := w.recorder.Load(); rec != nil {
		rec.Observe(e)
	}
	w.eventMu.Lock()
	defer w.eventMu.Unlock()
	// Provider and Sidecar counters are independent. A snapshot needs one
	// sequence across both streams, including events arriving concurrently.
	w.sequence++
	e.Sequence = w.sequence
	if e.Diff == nil && len(e.Data) <= 32<<10 {
		if len(w.trace) >= 64 {
			copy(w.trace, w.trace[1:])
			w.trace = w.trace[:63]
		}
		w.trace = append(w.trace, e)
	}
	for ch, topics := range w.listeners {
		if !slices.Contains(topics, "*") && !slices.Contains(topics, e.Topic) {
			continue
		}
		select {
		case ch <- e:
		default:
			delete(w.listeners, ch)
			close(ch)
		}
	}
	return e.Sequence
}

func (w *workspace) publish(ctx context.Context, topic string, data json.RawMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(data) > 1<<20 || len(topic) > 128 {
		return errors.New("event exceeds limits")
	}
	depth, _ := ctx.Value(busDepth{}).(int)
	if depth >= 8 {
		return errors.New("bus rule chain exceeds eight hops")
	}
	if !w.host.enqueue(busMessage{target: w.id, event: graph.Event{Topic: topic, Data: data}, depth: depth + 1}) {
		return errors.New("bus queue full")
	}
	w.host.sc.Publish(topic, w.id, data)
	return nil
}

func (w *workspace) events(ctx context.Context, filter graph.Subscription) (<-chan graph.Event, error) {
	w.eventMu.Lock()
	defer w.eventMu.Unlock()
	if len(w.listeners) >= 64 || w.ctx.Err() != nil {
		return nil, errors.New("event subscription unavailable")
	}
	ch := make(chan graph.Event, 16)
	w.listeners[ch] = slices.Clone(filter.Topics)
	context.AfterFunc(ctx, func() {
		w.eventMu.Lock()
		defer w.eventMu.Unlock()
		if _, ok := w.listeners[ch]; ok {
			delete(w.listeners, ch)
			close(ch)
		}
	})
	return ch, nil
}

func (h *host) workspace(key string) (*workspace, error) {
	if key == "" {
		key = "local"
	}
	if w := h.work[key]; w != nil {
		return w, nil
	}
	if len(h.work) >= 32 {
		return nil, errors.New("too many target sessions")
	}
	var sess target.Session
	if key != "local" {
		var ok bool
		sess, ok = target.LoadSessions()[key]
		if !ok {
			return nil, fmt.Errorf("no connected session %q, run attach first", key)
		}
		if sess.PID <= 0 || cdp.ListenerPID(sess.Port) != sess.PID {
			return nil, errors.New("stale target session, run attach again")
		}
	}
	ctx, cancel := context.WithCancel(h.ctx)
	w := &workspace{host: h, writers: make(map[[2]uintptr]*uia.Provider), claims: make(map[string]string), id: key, ctx: ctx, cancel: cancel, session: sess, packages: make(map[string]*installedPackage), references: make(map[[2]string]*modpkg.Reference), owners: make(map[string]string), vdp: make(map[string]*vdp.Client), snapshots: make(map[string]diff.Snapshot), listeners: make(map[chan graph.Event][]string)}
	w.graph = graph.NewRegistry(func(e graph.Event) {
		if w.ctx.Err() != nil {
			return
		}
		// Legacy peers receive only the sequence. The same restricted
		// projection serves Studio and peers opting into driver events.
		sequence := w.record(sidecar.SanitizeDriverEvent(e))
		summary := h.sc.PublishDriverEvent(w.id, e, sequence)
		if s := h.studio.Load(); s != nil {
			s.Publish(studio.Event{Kind: "bus", Target: w.id, Name: e.Topic, Data: summary})
		}
	})
	w.mods = runtime.New(ctx, runtime.Host{Graph: w.graph, Driver: w.driver, Publish: w.publish, OnError: w.report, Actions: w.actions()})
	h.work[key] = w
	return w, nil
}

func (w *workspace) attachPage(ctx context.Context, tab string) error {
	if w.id == "local" {
		return nil
	}
	if w.page != nil {
		if tab != "" && !strings.Contains(strings.ToLower(w.page.Target.ID+" "+w.page.Target.Title+" "+w.page.Target.URL), strings.ToLower(tab)) {
			return errors.New("session is already bound to another tab")
		}
		return nil
	}
	p, err := cdp.OpenPage(ctx, w.session, tab)
	if err != nil {
		return err
	}
	if err = p.Track(ctx, w.session); err != nil {
		return errors.Join(err, p.Close())
	}
	if err = w.graph.Register(p); err != nil {
		return errors.Join(err, p.Close())
	}
	w.page = p
	w.host.watch(w, p.Done())
	return nil
}

func (h *host) watch(w *workspace, done <-chan struct{}) {
	h.wg.Go(func() {
		select {
		case <-w.ctx.Done():
			return
		case <-done:
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.work[w.id] == w && (w.page != nil && w.page.Done() == done || w.managed != nil && w.managed.Done() == done) {
			if _, err := h.release(w); err != nil {
				w.report(err)
			}
		}
	})
}

func (h *host) release(w *workspace) (int, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var errs []error
	add := func(err error) {
		if err != nil {
			errs = append(errs, err)
		}
	}
	if w.gateway != nil {
		add(w.gateway.Close())
		w.gateway = nil
	}
	add(w.stopTrace())
	add(w.stopCommands())
	add(w.mods.Close())
	if w.shader != nil {
		_, err := w.shaderCommand(ctx, "shader.undo", Request{})
		add(err)
	}
	for key, p := range w.writers {
		add(p.Close())
		delete(w.writers, key)
	}
	if w.history != nil && w.historyScope.browser() {
		b := w.historyScope.Browser
		b.Eval = w.page.Eval
		add(w.history.ResetWith(ctx, branch.Hooks{
			Capture: b.Capture, Restore: b.Restore,
			ReadOnly: []diff.Layer{diff.Graph, diff.Bus, diff.VDP},
		}))
	}
	if w.bridge != nil {
		add(w.bridge.close())
	}
	if w.room != nil {
		add(w.room.Close())
	}
	if w.mirror != nil {
		add(w.mirror.Close())
		add(w.discharge("graft"))
	}
	if w.overlay != nil {
		add(w.overlay.Close())
		add(w.discharge("layer"))
	}
	if w.tape != nil {
		add(w.tape.Close())
	}
	pages := 0
	if w.managed != nil {
		var err error
		pages, err = w.managed.Close()
		add(err)
		w.managed = nil
		add(target.DeleteAppliedMod(w.session.AppID, w.session.Isolated))
	} else if w.page != nil {
		pages = 1
	}
	w.cancel()
	w.eventMu.Lock()
	for ch := range w.listeners {
		delete(w.listeners, ch)
		close(ch)
	}
	w.eventMu.Unlock()
	add(w.graph.Close())
	for id := range w.vdp {
		add(w.discharge("pipe/" + id))
	}
	delete(h.work, w.id)
	return pages, errors.Join(errs...)
}

func (h *host) clear() (int, error) {
	h.clearing = true
	defer func() { h.clearing = false }()
	var errs []error
	for _, key := range slices.Sorted(maps.Keys(h.watches)) {
		if err := h.stopWatch(key); err != nil {
			errs = append(errs, err)
		}
	}
	count := 0
	for _, key := range slices.Sorted(maps.Keys(h.work)) {
		n, err := h.release(h.work[key])
		count += n
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", key, err))
		}
	}
	return count, errors.Join(errs...)
}

func (h *host) close() error {
	h.mu.Lock()
	h.closed = true
	s := h.studio.Swap(nil)
	_, err := h.clear()
	h.cancel()
	h.mu.Unlock()
	if s != nil {
		err = errors.Join(err, s.Close())
	}
	h.wg.Wait()
	return err
}
