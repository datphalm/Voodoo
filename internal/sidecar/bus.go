package sidecar

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	busSendCap = 128
	busMaxSubs = 128
)

type busPeer struct {
	*wsClient
	id, app string
	subs    map[string]struct{}
}

type busHub struct {
	event   func(string, string, json.RawMessage)
	baseCtx context.Context
	wg      *sync.WaitGroup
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

func (b *busHub) publish(topic, fromApp, fromID string, rawData json.RawMessage) int {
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

	frame, err := json.Marshal(struct {
		Type    string          `json:"type"`
		Topic   string          `json:"topic"`
		FromApp string          `json:"fromApp,omitempty"`
		FromID  string          `json:"fromId,omitempty"`
		Data    json.RawMessage `json:"data"`
		TS      int64           `json:"ts"`
	}{Type: "event", Topic: topic, FromApp: fromApp, FromID: fromID, Data: rawData, TS: time.Now().UnixMilli()})
	if err != nil {
		return 0
	}
	for _, p := range targets {
		p.enqueueData(frame)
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
	n := b.publish(req.Topic, truncateStr(strings.TrimSpace(req.App), 64), "http", req.Data)
	writeJSON(w, http.StatusOK, map[string]any{"topic": req.Topic, "delivered": n})
}

func (b *busHub) handleWS(w http.ResponseWriter, r *http.Request) {
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(wsReadLimit)

	p := &busPeer{
		wsClient: newWSClient(b.baseCtx, 0, busSendCap),
		id:       "b_" + randHex(6),
		app:      truncateStr(strings.TrimSpace(r.URL.Query().Get("app")), 64),
		subs:     make(map[string]struct{}),
	}
	b.mu.Lock()
	b.peers[p.id] = p
	b.mu.Unlock()

	p.startWriter(b.wg, conn)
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
