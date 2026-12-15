package sidecar

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/graph"
)

const (
	busSendCap = 128
	busMaxSubs = 128
)

type busPeer struct {
	*wsClient
	id, app      string
	subs         map[string]struct{}
	driverEvents bool
}

type busHub struct {
	event   func(string, string, json.RawMessage)
	baseCtx context.Context
	mu      sync.RWMutex
	peers   map[string]*busPeer
}

func (b *busHub) stats() (peers, topics int) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	uniq := make(map[string]struct{})
	for _, p := range b.peers {
		for t := range p.subs {
			uniq[t] = struct{}{}
		}
	}
	return len(b.peers), len(uniq)
}

// Only the registry can produce these notifications. Never forward raw
// event data, names of user fields, node IDs, diffs or provider credentials.
func driverTopic(topic string) string {
	switch topic {
	case "native.rollback":
		return "native"
	case "gfx.swap":
		return "gfx"
	case "vm.mutate", "vm.watch":
		return "vm"
	case "net.trace":
		return "net"
	}
	return ""
}

// SanitizeDriverEvent removes provider-controlled fields before the host
// records a reserved event. Retain only its registry-assigned provider scope.
func SanitizeDriverEvent(e graph.Event) graph.Event {
	driver := driverTopic(e.Topic)
	if driver == "" {
		return e
	}
	safe := graph.Event{Sequence: e.Sequence, Topic: e.Topic}
	if strings.HasPrefix(string(e.Node), driver+"/") {
		safe.Node = graph.NodeID(driver + "/")
	}
	return safe
}

// PublishDriverEvent projects a registry notification onto the authenticated
// bus and returns the same safe summary for Studio. Clients opt in with
// /ws/bus?driverEvents=1. The default notification stays sequence-only.
func (s *Server) PublishDriverEvent(app string, e graph.Event, sequence uint64) json.RawMessage {
	legacy, _ := json.Marshal(struct {
		Sequence uint64 `json:"sequence"`
	}{sequence})
	driver := driverTopic(e.Topic)
	if driver == "" {
		s.Publish(e.Topic, app, legacy)
		return legacy
	}
	if !strings.HasPrefix(string(e.Node), driver+"/") {
		return legacy
	}
	safe, _ := json.Marshal(struct {
		Sequence uint64 `json:"sequence"`
		Driver   string `json:"driver"`
		Event    string `json:"event"`
	}{sequence, driver, e.Topic})
	s.bus.deliver(e.Topic, app, "host", legacy, safe)
	return safe
}

func (b *busHub) publish(topic, fromApp, fromID string, rawData json.RawMessage) int {
	if driverTopic(topic) != "" {
		return 0
	}
	return b.deliver(topic, fromApp, fromID, rawData, nil)
}

func (b *busHub) deliver(topic, fromApp, fromID string, rawData, structured json.RawMessage) int {
	if topic == "" {
		return 0
	}
	if len(rawData) == 0 {
		rawData = json.RawMessage("null")
	}

	if b.event != nil && fromID != "host" {
		b.event(topic, fromApp, rawData)
	}
	b.mu.RLock()
	var targets []*busPeer
	for _, p := range b.peers {
		for pat := range p.subs {
			if matchTopic(pat, topic) {
				targets = append(targets, p)
				break
			}
		}
	}
	b.mu.RUnlock()
	if len(targets) == 0 {
		return 0
	}

	event := struct {
		Type    string          `json:"type"`
		Topic   string          `json:"topic"`
		FromApp string          `json:"fromApp,omitempty"`
		FromID  string          `json:"fromId,omitempty"`
		Data    json.RawMessage `json:"data"`
		TS      int64           `json:"ts"`
	}{Type: "event", Topic: topic, FromApp: fromApp, FromID: fromID, Data: rawData, TS: time.Now().UnixMilli()}
	frame, err := json.Marshal(event)
	if err != nil {
		return 0
	}
	var detail []byte
	for _, p := range targets {
		if p.driverEvents && structured != nil {
			if detail == nil {
				event.Data = structured
				detail, err = json.Marshal(event)
				if err != nil {
					return 0
				}
			}
			p.enqueueData(detail)
		} else {
			p.enqueueData(frame)
		}
	}
	return len(targets)
}

func (b *busHub) handleHTTPPublish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Topic string          `json:"topic"`
		App   string          `json:"app"`
		Data  json.RawMessage `json:"data"`
	}
	if !readJSONBody(w, r, wsReadLimit, &req) {
		return
	}
	req.Topic = strings.TrimSpace(req.Topic)
	if req.Topic == "" {
		writeError(w, http.StatusBadRequest, "topic is required")
		return
	}
	if driverTopic(req.Topic) != "" {
		writeError(w, http.StatusForbidden, "reserved driver event")
		return
	}
	n := b.publish(req.Topic, truncateStr(strings.TrimSpace(req.App), 64), "http", req.Data)
	writeJSON(w, http.StatusOK, map[string]any{"topic": req.Topic, "delivered": n})
}

func (b *busHub) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := acceptPageSocket(w, r)
	if err != nil {
		return
	}
	conn.SetReadLimit(wsReadLimit)

	query := r.URL.Query()
	p := &busPeer{
		wsClient:     newWSClient(b.baseCtx, 0, busSendCap),
		id:           "b_" + randHex(6),
		app:          truncateStr(strings.TrimSpace(query.Get("app")), 64),
		driverEvents: len(query["driverEvents"]) == 1 && query.Get("driverEvents") == "1",
		subs:         make(map[string]struct{}),
	}
	b.mu.Lock()
	b.peers[p.id] = p
	b.mu.Unlock()

	p.startWriter(conn)
	defer func() {
		b.mu.Lock()
		delete(b.peers, p.id)
		b.mu.Unlock()
		p.closeConn(conn, "slow subscriber evicted")
	}()

	for {
		msgType, raw, err := conn.Read(p.ctx)
		if err != nil {
			return
		}
		if msgType != websocket.MessageText && msgType != websocket.MessageBinary {
			continue
		}
		var in struct {
			Type  string          `json:"type"`
			Topic string          `json:"topic"`
			Data  json.RawMessage `json:"data"`
		}
		if json.Unmarshal(raw, &in) != nil {
			continue
		}
		topic := truncateStr(strings.TrimSpace(in.Topic), 128)
		if topic == "" {
			continue
		}
		switch in.Type {
		case "subscribe":
			b.mu.Lock()
			if len(p.subs) < busMaxSubs {
				p.subs[topic] = struct{}{}
			}
			b.mu.Unlock()
		case "unsubscribe":
			b.mu.Lock()
			delete(p.subs, topic)
			b.mu.Unlock()
		case "publish":
			b.publish(topic, p.app, p.id, in.Data)
		}
	}
}

func matchTopic(pattern, topic string) bool {
	if pattern == "*" {
		return true
	}
	pi, ti, star, match := 0, 0, -1, 0
	for ti < len(topic) {
		if pi < len(pattern) && pattern[pi] == topic[ti] {
			pi++
			ti++
			continue
		}
		if pi < len(pattern) && pattern[pi] == '*' {
			star = pi
			match = ti
			pi++
			continue
		}
		if star != -1 {
			pi = star + 1
			match++
			ti = match
			continue
		}
		return false
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}
