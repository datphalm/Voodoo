package expose

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/graph"
)

func permits(names []string, name string) bool {
	return slices.Contains(names, "*") || slices.Contains(names, name)
}

func (s *Server) canWrite(name string) bool {
	return permits(s.cfg.Spec.Actions, "state.write") || slices.Contains(s.cfg.Spec.Actions, "state.write:"+name)
}

func (s *Server) project(n graph.Node) graph.Node {
	actions := make([]graph.ActionSpec, 0, len(n.Actions))
	for _, a := range n.Actions {
		if a.Reversible && permits(s.cfg.Spec.Actions, a.Name) && a.Name != "bus.publish" && a.Name != "state.write" && !strings.HasPrefix(a.Name, "state.write:") {
			actions = append(actions, a)
		}
	}
	n.Actions = actions
	n.Cells = slices.Clone(n.Cells)
	for i, c := range n.Cells {
		n.Cells[i].Writable = c.Writable && s.canWrite(c.Name)
	}
	return n
}

// A client selector can narrow a projection but cannot widen it. Do not
// concatenate CSS selectors (commas and nested groups change their scope).
func (s *Server) scope(ctx context.Context) (map[graph.NodeID]graph.Node, error) {
	if len(s.cfg.Spec.Selectors) == 0 {
		return nil, errDenied
	}
	visible := make(map[graph.NodeID]graph.Node)
	for _, css := range s.cfg.Spec.Selectors {
		nodes, err := s.cfg.Graph.Query(ctx, graph.Selector{CSS: css})
		if err != nil {
			return nil, err
		}
		for _, n := range nodes {
			visible[n.ID] = n
		}
	}
	return visible, nil
}

func (s *Server) query(ctx context.Context, q graph.Selector) ([]graph.Node, error) {
	if len(s.cfg.Spec.Selectors) == 0 {
		return nil, errDenied
	}
	nodes, err := s.cfg.Graph.Query(ctx, q)
	if err != nil {
		return nil, err
	}
	var allowed map[graph.NodeID]graph.Node
	if !slices.Contains(s.cfg.Spec.Selectors, "*") {
		if allowed, err = s.scope(ctx); err != nil {
			return nil, err
		}
	}
	return s.projectNodes(nodes, allowed), nil
}

func (s *Server) projectNodes(nodes []graph.Node, allowed map[graph.NodeID]graph.Node) []graph.Node {
	out := make([]graph.Node, 0, len(nodes))
	for _, n := range nodes {
		if allowed != nil {
			// Use the authorized snapshot rather than a stale client query hit.
			var ok bool
			if n, ok = allowed[n.ID]; !ok {
				continue
			}
			if _, ok = allowed[n.Parent]; !ok {
				n.Parent = ""
			}
		}
		out = append(out, s.project(n))
	}
	return out
}

func (s *Server) call(ctx context.Context, r *http.Request) (any, error) {
	switch r.URL.Path {
	case "/graph", "/graph/query":
		var q graph.Selector
		if r.Method == http.MethodGet {
			p, err := url.ParseQuery(r.URL.RawQuery)
			if err != nil {
				return nil, errInvalid
			}
			for k, v := range p {
				if len(v) != 1 || (k != "selector" && k != "provider" && k != "kind") {
					return nil, errInvalid
				}
			}
			q = graph.Selector{CSS: p.Get("selector"), Provider: p.Get("provider"), Kind: graph.ProviderKind(p.Get("kind"))}
		} else if err := decode(r, &q); err != nil {
			return nil, err
		}
		return s.query(ctx, q)
	case "/bus/publish":
		var msg struct {
			Topic string          `json:"topic"`
			Data  json.RawMessage `json:"data"`
		}
		if err := decode(r, &msg); err != nil {
			return nil, err
		}
		if msg.Topic == "" || strings.TrimSpace(msg.Topic) != msg.Topic || len(msg.Topic) > 128 || len(msg.Data) == 0 {
			return nil, errInvalid
		}
		if s.cfg.Publish == nil || !permits(s.cfg.Spec.Actions, "bus.publish") || !permits(s.cfg.Spec.Topics, msg.Topic) {
			return nil, errDenied
		}
		return map[string]string{"topic": msg.Topic}, s.cfg.Publish(ctx, msg.Topic, msg.Data)
	}
	var ref graph.CellRef
	var write graph.Write
	var invoke graph.Action
	switch r.URL.Path {
	case "/state/read":
		if err := decode(r, &ref); err != nil {
			return nil, err
		}
	case "/state/write":
		if err := decode(r, &write); err != nil {
			return nil, err
		}
		if len(write.Value) == 0 {
			return nil, errInvalid
		}
		ref = write.Cell
	case "/actions/invoke":
		if err := decode(r, &invoke); err != nil {
			return nil, err
		}
		ref = graph.CellRef{Node: invoke.Node, Name: invoke.Name}
	}
	if ref.Node == "" || ref.Name == "" {
		return nil, errInvalid
	}
	if r.URL.Path != "/state/read" {
		ctx = graph.WithOwner(ctx, "expose")
		s.change.Lock()
		defer s.change.Unlock()
		if len(s.undo) >= maxEffects {
			return nil, errFull
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	visible, err := s.scope(ctx)
	if err != nil {
		return nil, err
	}
	n, ok := visible[ref.Node]
	if !ok {
		return nil, errDenied
	}
	n = s.project(n)
	var result graph.Effect
	if invoke.Name != "" {
		if !slices.ContainsFunc(n.Actions, func(a graph.ActionSpec) bool { return a.Name == invoke.Name }) {
			return nil, errDenied
		}
		result, err = s.cfg.Graph.Invoke(ctx, invoke)
	} else {
		idx := slices.IndexFunc(n.Cells, func(c graph.StateCell) bool { return c.Name == ref.Name })
		if idx < 0 {
			return nil, errDenied
		}
		if r.URL.Path == "/state/read" {
			cell, err := s.cfg.Graph.Read(ctx, ref)
			cell.Writable = cell.Writable && n.Cells[idx].Writable
			return cell, err
		}
		if !n.Cells[idx].Writable {
			return nil, errDenied
		}
		result, err = s.cfg.Graph.Write(ctx, write)
	}
	if result.UndoID != "" {
		s.undo = append(s.undo, result.UndoID)
		result.UndoID = ""
	} else if err == nil {
		err = errors.New("provider returned no rollback handle")
	}
	return result, err
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		w.WriteHeader(http.StatusUpgradeRequired)
		return
	}
	if len(s.cfg.Spec.Topics) == 0 {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	select {
	case s.streams <- struct{}{}:
		defer func() { <-s.streams }()
	default:
		w.WriteHeader(http.StatusTooManyRequests)
		return
	}
	ctx, cancel := context.WithCancel(s.ctx)
	defer cancel()
	setup := time.AfterFunc(5*time.Second, cancel)
	ch, err := s.cfg.Subscribe(ctx, graph.Subscription{Topics: slices.Clone(s.cfg.Spec.Topics)})
	if !setup.Stop() || err != nil || ch == nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{OriginPatterns: s.cfg.Spec.Origins})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1024)
	ctx = conn.CloseRead(ctx)
	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if !permits(s.cfg.Spec.Topics, ev.Topic) {
				continue
			}
			send, stop := context.WithTimeout(ctx, 3*time.Second)
			if !s.filterEvent(send, &ev) {
				stop()
				continue
			}
			buf, err := json.Marshal(ev)
			if err != nil || len(buf) > maxReply {
				stop()
				return
			}
			err = conn.Write(send, websocket.MessageText, buf)
			stop()
			if err != nil {
				return
			}
		}
	}
}

func (s *Server) filterEvent(ctx context.Context, ev *graph.Event) bool {
	if ev.Node == "" && ev.Diff == nil {
		return true
	}
	all := slices.Contains(s.cfg.Spec.Selectors, "*")
	var visible map[graph.NodeID]graph.Node
	if !all {
		var err error
		visible, err = s.scope(ctx)
		if err != nil {
			return false
		}
		if _, ok := visible[ev.Node]; ev.Node != "" && !ok {
			return false
		}
	}
	if ev.Diff != nil {
		d := *ev.Diff
		d.Added = s.projectNodes(d.Added, visible)
		d.Updated = s.projectNodes(d.Updated, visible)
		if !all {
			d.Removed = nil
		}
		ev.Diff = &d
		ev.Data = nil
	}
	return true
}
