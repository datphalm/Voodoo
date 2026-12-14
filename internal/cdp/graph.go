package cdp

import (
	"context"
	"crypto/rand"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"voodoo/internal/ghost"
	"voodoo/internal/graph"
	"voodoo/internal/target"
)

//go:embed graph.js
var graphJS string

// Page owns one flattened target session. All graph and state operations stay
// on this tab even if another tab becomes active.
type Page struct {
	client          *CDPClient
	sid, key, claim string
	Target          target.CDPTarget
	mu              sync.Mutex
	subscribed      bool
	closed          bool
	wg              sync.WaitGroup
}

func OpenPage(ctx context.Context, s target.Session, filter string) (*Page, error) {
	c, err := DialCDP(ctx, s.BrowserWSURL)
	if err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			_ = c.Close()
		}
	}()
	infos, err := c.targets(ctx)
	if err != nil {
		return nil, err
	}
	var pages []target.CDPTarget
	if filter == "" {
		filter = s.TabID
	}
	for _, info := range infos {
		t := info.asTarget()
		if (isEligiblePageTarget(t) || t.Type == "page" && t.URL == "about:blank" || selectedRunner(t, filter, s.Isolated && s.AppID == "chrome")) && tabMatches(t, filter) {
			if filter != "" && t.ID == filter {
				pages = []target.CDPTarget{t}
				break
			}
			pages = append(pages, t)
		}
	}
	if len(pages) != 1 {
		return nil, fmt.Errorf("matched %d pages, select one with --tab", len(pages))
	}
	sid, err := c.attach(ctx, pages[0].ID)
	if err != nil {
		return nil, err
	}
	p := &Page{client: c, sid: sid, Target: pages[0], key: "__voodooGraph" + rand.Text()}
	if err = c.Call(ctx, sid, "Runtime.enable", nil, nil); err != nil {
		return nil, err
	}
	if err = c.Call(ctx, sid, "Runtime.addBinding", map[string]string{"name": p.key}, nil); err != nil {
		return nil, err
	}
	if err = c.Call(ctx, sid, "Page.enable", nil, nil); err != nil {
		return nil, err
	}
	ok = true
	return p, nil
}

func (*Page) ID() string               { return "cdp" }
func (*Page) Kind() graph.ProviderKind { return graph.CDP }
func (p *Page) Done() <-chan struct{}  { return p.client.Done() }

func (p *Page) Input() ghost.Dispatcher {
	return ghost.CDP{Session: p.sid, Call: p.client.Call}
}

func (p *Page) Call(ctx context.Context, method string, params, out any) error {
	return p.client.Call(ctx, p.sid, method, params, out)
}

func (p *Page) AddInit(ctx context.Context, source string) (string, error) {
	var script struct{ Identifier string }
	err := p.Call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]string{"source": source}, &script)
	return script.Identifier, err
}

func (p *Page) RemoveInit(ctx context.Context, id string) error {
	return p.Call(ctx, "Page.removeScriptToEvaluateOnNewDocument", map[string]string{"identifier": id}, nil)
}

func (p *Page) Eval(ctx context.Context, expr string) (json.RawMessage, error) {
	var out json.RawMessage
	err := evalScript(ctx, p.client, p.sid, expr, &out)
	return out, err
}

func (p *Page) run(ctx context.Context, op string, args, dst any) error {
	data, err := json.Marshal([]any{p.key, op, args})
	if err != nil {
		return err
	}
	expr := "(" + graphJS + ")(..." + string(data) + ")"
	return evalScript(ctx, p.client, p.sid, expr, dst)
}

func (p *Page) Query(ctx context.Context, s graph.Selector) ([]graph.Node, error) {
	var nodes []graph.Node
	if err := p.run(ctx, "query", nil, &nodes); err != nil {
		return nil, err
	}
	return graph.Filter(nodes, s)
}

func (p *Page) Read(ctx context.Context, ref graph.CellRef) (graph.StateCell, error) {
	var out graph.StateCell
	err := p.run(ctx, "read", graph.Write{Cell: ref, Value: json.RawMessage("null")}, &out)
	return out, err
}

func (p *Page) Write(ctx context.Context, w graph.Write) (graph.Effect, error) {
	var out graph.Effect
	err := p.run(ctx, "write", w, &out)
	return out, err
}

func (p *Page) Invoke(ctx context.Context, a graph.Action) (graph.Effect, error) {
	w := graph.Write{Cell: graph.CellRef{Node: a.Node, Name: "hidden"}}
	switch a.Name {
	case "hide":
		w.Value = json.RawMessage("true")
	case "show":
		w.Value = json.RawMessage("false")
	case "setText":
		w.Cell.Name = "text"
		var arg struct{ Text *string }
		if json.Unmarshal(a.Args, &arg) == nil && arg.Text != nil {
			w.Value, _ = json.Marshal(*arg.Text)
		} else {
			w.Value = a.Args
		}
	default:
		return graph.Effect{}, errors.ErrUnsupported
	}
	return p.Write(ctx, w)
}

func (p *Page) Rollback(ctx context.Context, id string) error {
	return p.run(ctx, "undo", id, nil)
}

func (p *Page) Subscribe(ctx context.Context, s graph.Subscription) (<-chan graph.Event, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.subscribed {
		return nil, errors.New("page subscriptions are multiplexed by the graph registry")
	}
	bounded, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	nodes, err := p.Query(bounded, s.Selector)
	if err != nil {
		return nil, err
	}
	p.subscribed = true
	out := make(chan graph.Event, 8)
	p.wg.Go(func() {
		defer close(out)
		defer func() { p.mu.Lock(); p.subscribed = false; p.mu.Unlock() }()
		prev := make(map[graph.NodeID]uint64, len(nodes))
		for _, n := range nodes {
			prev[n.ID] = n.Revision
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-p.client.Done():
				return
			case e := <-p.client.Events():
				if e.Method == "Target.detachedFromTarget" {
					var info struct{ SessionID string }
					if json.Unmarshal(e.Params, &info) == nil && info.SessionID == p.sid {
						_ = p.client.Close()
						return
					}
				}
				if e.SessionID != p.sid {
					continue
				}
				switch e.Method {
				case "Runtime.bindingCalled":
					var b struct{ Name string }
					if json.Unmarshal(e.Params, &b) != nil || b.Name != p.key {
						continue
					}
				case "Page.domContentEventFired":
				default:
					continue
				}
				call, cancel := context.WithTimeout(ctx, 2*time.Second)
				current, err := p.Query(call, s.Selector)
				cancel()
				if err != nil {
					continue
				}
				var d graph.GraphDiff
				next := make(map[graph.NodeID]uint64, len(current))
				for _, n := range current {
					if rev, ok := prev[n.ID]; !ok {
						d.Added = append(d.Added, n)
					} else if rev != n.Revision {
						d.Updated = append(d.Updated, n)
					}
					next[n.ID] = n.Revision
					delete(prev, n.ID)
				}
				for id := range prev {
					d.Removed = append(d.Removed, id)
				}
				slices.Sort(d.Removed)
				prev = next
				if len(d.Added)+len(d.Removed)+len(d.Updated) > 0 {
					select {
					case out <- graph.Event{Topic: "graph.changed", Diff: &d}:
					case <-ctx.Done():
						return
					case <-p.client.Done():
						return
					}
				}
			}
		}
	})
	return out, nil
}

func (p *Page) Close() error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	p.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var err error
	disconnected := false
	select {
	case <-p.client.Done():
		disconnected = true
	default:
		err = p.run(ctx, "close", nil, nil)
		_ = p.client.Call(ctx, p.sid, "Runtime.removeBinding", map[string]string{"name": p.key}, nil)
		key, _ := json.Marshal(p.key)
		_ = evalScript(ctx, p.client, p.sid, "delete window["+string(key)+"]", nil)
		p.client.detach(ctx, p.sid)
	}
	_ = p.client.Close()
	p.wg.Wait()
	if p.claim != "" {
		return finishClaim(p.claim, disconnected || err != nil)
	}
	return err
}
