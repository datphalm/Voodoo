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
	roomCtrlCap = 32
	roomDataCap = 128
)

type PeerSnapshot struct {
	ID   string          `json:"id"`
	App  string          `json:"app,omitempty"`
	Name string          `json:"name,omitempty"`
	Meta json.RawMessage `json:"meta,omitempty"`
}

type roomFrame struct {
	Type   string          `json:"type"`
	Room   string          `json:"room,omitempty"`
	Self   *PeerSnapshot   `json:"self,omitempty"`
	Peer   *PeerSnapshot   `json:"peer,omitempty"`
	Peers  []PeerSnapshot  `json:"peers,omitempty"`
	PeerID string          `json:"peerId,omitempty"`
	From   string          `json:"from,omitempty"`
	To     string          `json:"to,omitempty"`
	Event  string          `json:"event,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
	TS     int64           `json:"ts,omitempty"`
}

type roomPeer struct {
	*wsClient
	id, app, name string
	meta          json.RawMessage
}

func (p *roomPeer) snapshot() PeerSnapshot {
	return PeerSnapshot{ID: p.id, App: p.app, Name: p.name, Meta: p.meta}
}

type room struct {
	name  string
	mu    sync.RWMutex
	peers map[string]*roomPeer
}

type roomHub struct {
	baseCtx context.Context
	wg      *sync.WaitGroup
	mu      sync.RWMutex
	rooms   map[string]*room
}

func (h *roomHub) getOrCreate(name string) *room {
	h.mu.Lock()
	defer h.mu.Unlock()
	r, ok := h.rooms[name]
	if !ok {
		r = &room{name: name, peers: make(map[string]*roomPeer)}
		h.rooms[name] = r
	}
	return r
}

func (h *roomHub) removePeer(r *room, id string) {
	r.mu.Lock()
	delete(r.peers, id)
	remaining := len(r.peers)
	if remaining == 0 {
		r.mu.Unlock()
		h.mu.Lock()
		// Re-check under both locks to avoid racing with a concurrent join.
		r.mu.RLock()
		if len(r.peers) == 0 {
			delete(h.rooms, r.name)
		}
		r.mu.RUnlock()
		h.mu.Unlock()
		return
	}
	targets := make([]*roomPeer, 0, remaining)
	for _, p := range r.peers {
		targets = append(targets, p)
	}
	r.mu.Unlock()

	broadcastCtrl(targets, roomFrame{Type: "leave", Room: r.name, PeerID: id})
}

func (h *roomHub) stats() (rooms, peers int, list map[string]int) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	rooms = len(h.rooms)
	if rooms > 0 {
		list = make(map[string]int, rooms)
	}
	for name, r := range h.rooms {
		r.mu.RLock()
		n := len(r.peers)
		r.mu.RUnlock()
		peers += n
		if list != nil {
			list[name] = n
		}
	}
	return rooms, peers, list
}

func (h *roomHub) handleWS(w http.ResponseWriter, req *http.Request) {
	roomName := req.PathValue("room")
	if !isValidIdent(roomName) {
		writeError(w, http.StatusBadRequest, "invalid room id")
		return
	}
	conn, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
	if err != nil {
		return
	}
	conn.SetReadLimit(wsReadLimit)

	q := req.URL.Query()
	reqID := strings.TrimSpace(q.Get("peer"))
	p := &roomPeer{
		wsClient: newWSClient(h.baseCtx, roomCtrlCap, roomDataCap),
		app:      truncateStr(strings.TrimSpace(q.Get("app")), 64),
		name:     truncateStr(strings.TrimSpace(q.Get("name")), 64),
	}

	rm := h.getOrCreate(roomName)
	rm.mu.Lock()
	if isValidIdent(reqID) && rm.peers[reqID] == nil {
		p.id = reqID
	} else {
		for p.id == "" {
			if cand := "p_" + randHex(6); rm.peers[cand] == nil {
				p.id = cand
			}
		}
	}
	existing := make([]*roomPeer, 0, len(rm.peers))
	snaps := make([]PeerSnapshot, 0, len(rm.peers)+1)
	for _, op := range rm.peers {
		existing = append(existing, op)
		snaps = append(snaps, op.snapshot())
	}
	selfSnap := p.snapshot()
	snaps = append(snaps, selfSnap)
	rm.peers[p.id] = p
	wb, _ := json.Marshal(roomFrame{Type: "welcome", Room: roomName, Self: &selfSnap, Peers: snaps})
	p.enqueueCtrl(wb)
	rm.mu.Unlock()

	broadcastCtrl(existing, roomFrame{Type: "join", Room: roomName, Peer: &selfSnap})
	p.startWriter(h.wg, conn)
	defer func() {
		h.removePeer(rm, p.id)
		p.closeConn(conn, "slow consumer evicted")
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
			To    string          `json:"to"`
			Event string          `json:"event"`
			Data  json.RawMessage `json:"data"`
			Meta  json.RawMessage `json:"meta"`
			TS    int64           `json:"ts"`
		}
		if json.Unmarshal(raw, &in) != nil {
			continue
		}
		switch in.Type {
		case "", "msg":
			payload := in.Data
			if len(payload) == 0 {
				payload = json.RawMessage("null")
			}
			out, err := json.Marshal(roomFrame{
				Type: "msg", Room: roomName, From: p.id, To: in.To,
				Event: truncateStr(in.Event, 64), Data: payload, TS: time.Now().UnixMilli(),
			})
			if err != nil {
				continue
			}
			rm.mu.RLock()
			if in.To != "" {
				if dst := rm.peers[in.To]; dst != nil && dst != p {
					dst.enqueueData(out)
				}
			} else {
				for _, dst := range rm.peers {
					if dst != p {
						dst.enqueueData(out)
					}
				}
			}
			rm.mu.RUnlock()

		case "meta":
			if len(in.Meta) > maxMetaBytes || (len(in.Meta) > 0 && !json.Valid(in.Meta)) {
				continue
			}
			rm.mu.Lock()
			p.meta = append(json.RawMessage(nil), in.Meta...)
			snap := p.snapshot()
			targets := make([]*roomPeer, 0, len(rm.peers))
			for _, op := range rm.peers {
				if op != p {
					targets = append(targets, op)
				}
			}
			rm.mu.Unlock()
			broadcastCtrl(targets, roomFrame{Type: "peer_meta", Room: roomName, Peer: &snap})

		case "ping":
			b, _ := json.Marshal(roomFrame{Type: "pong", TS: in.TS})
			p.enqueueCtrl(b)
		}
	}
}

func broadcastCtrl(targets []*roomPeer, frame roomFrame) {
	if len(targets) == 0 {
		return
	}
	b, _ := json.Marshal(frame)
	for _, t := range targets {
		t.enqueueCtrl(b)
	}
}
