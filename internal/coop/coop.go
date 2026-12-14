// Package coop projects an explicitly authorized UIA text control into a relay room.
package coop

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"voodoo/internal/graph"
	"voodoo/internal/layer"
	"voodoo/internal/relay"
	"voodoo/internal/uia"
)

type Config struct {
	Writer                 *uia.Provider
	HWND                   uintptr
	URL, Code, Token, Name string
}

type Status struct {
	PeerID    string  `json:"peerId"`
	HWND      uintptr `json:"hwnd"`
	Peers     int     `json:"peers"`
	Edits     int     `json:"edits"`
	Connected bool    `json:"connected"`
	Conflict  bool    `json:"conflict"`
	Failure   string  `json:"failure,omitempty"`
}

type Session struct {
	cancel  context.CancelFunc
	done    chan struct{}
	mu      sync.Mutex
	status  Status
	client  *relay.Client
	overlay *layer.Overlay
	writer  *uia.Provider
	cell    graph.CellRef
	text    string
	undo    []string
	roster  layer.Presence
}

type pointer struct {
	Name    string  `json:"name"`
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Visible bool    `json:"visible"`
}

type edit struct {
	Base string  `json:"base"`
	Text *string `json:"text"`
}

func validName(s string) bool {
	return strings.TrimSpace(s) != "" && utf8.ValidString(s) && utf8.RuneCountInString(s) <= 24 && !strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.In(r, unicode.Cf) })
}

func validText(s string) bool {
	return len(s) <= 8<<10 && !strings.ContainsRune(s, 0) && utf8.ValidString(s)
}

// A missing value is not an empty document. Go's JSON decoder accepts null
// into a string, which would otherwise publish a deletion on a stale read.
func decodeText(raw json.RawMessage) (string, bool) {
	var v string
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '"' || !utf8.Valid(raw) || json.Unmarshal(raw, &v) != nil || !validText(v) {
		return "", false
	}
	return v, true
}

func digest(s string) string {
	hash := sha256.Sum256([]byte(s))
	return hex.EncodeToString(hash[:])
}

func document(nodes []graph.Node, hwnd uintptr) (graph.CellRef, string, error) {
	// UIA walks parent before child. Exclude other windows in the same process,
	// secondary search fields and controls that no longer support ValuePattern.
	scope := make(map[graph.NodeID]bool)
	var ref graph.CellRef
	var text string
	var doc, ambiguous bool
	for _, n := range nodes {
		var h uintptr
		if n.Parent == "" {
			if json.Unmarshal(n.Attributes["hwnd"], &h) != nil || h != hwnd {
				continue
			}
		} else if !scope[n.Parent] {
			continue
		}
		scope[n.ID] = true
		if n.Attributes["protected"] != nil || n.Role != "document" && (n.Role != "edit" || doc) {
			continue
		}
		for _, c := range n.Cells {
			if c.Name != "value" || !c.Writable {
				continue
			}
			v, ok := decodeText(c.Value)
			if !ok {
				return graph.CellRef{}, "", errors.New("document unavailable or outside room limits")
			}
			isDoc := n.Role == "document"
			ambiguous = ref.Node != "" && doc == isDoc
			doc = isDoc
			ref = graph.CellRef{Node: n.ID, Name: c.Name}
			text = v
		}
	}
	if ref.Node == "" || ambiguous {
		return graph.CellRef{}, "", errors.New("select one writable UIA document up to 8 KiB")
	}
	return ref, text, nil
}

// The caller owns the private UIA writer and must keep it alive through Close.
func Start(parent context.Context, cfg Config) (*Session, error) {
	if cfg.Writer == nil || cfg.HWND == 0 || !validName(cfg.Name) {
		return nil, errors.New("select a native editor and a display name")
	}
	nodes, err := cfg.Writer.Query(parent, graph.Selector{})
	if err != nil {
		return nil, err
	}
	ref, text, err := document(nodes, cfg.HWND)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	client, err := relay.Join(ctx, cfg.URL, cfg.Code, cfg.Token)
	if err != nil {
		cancel()
		return nil, err
	}
	overlay, err := layer.AttachPresence(ctx, cfg.HWND)
	if err != nil {
		cancel()
		client.Close()
		return nil, err
	}
	s := &Session{cancel: cancel, done: make(chan struct{}), writer: cfg.Writer, cell: ref, text: text, client: client, overlay: overlay, roster: layer.Presence{Code: cfg.Code}, status: Status{Connected: true, PeerID: client.ID(), HWND: overlay.HWND()}}
	if err := overlay.SetPresence(s.roster); err != nil {
		cancel()
		client.Close()
		overlay.Close()
		return nil, err
	}
	go s.run(ctx, cfg.HWND, cfg.Name)
	return s, nil
}

func (s *Session) Status() Status { s.mu.Lock(); defer s.mu.Unlock(); return s.status }

func (s *Session) Close() error {
	s.cancel()
	<-s.done
	s.mu.Lock()
	defer s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	for len(s.undo) > 0 {
		i := len(s.undo) - 1
		if err := s.writer.Rollback(ctx, s.undo[i]); err != nil {
			s.status.Conflict = true
			return err
		}
		s.undo = s.undo[:i]
	}
	s.status.Conflict = false
	return s.overlay.Close()
}

func (s *Session) send(ctx context.Context, to, event string, v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return s.client.SendTo(ctx, to, event, b)
}

func (s *Session) refresh() error {
	s.mu.Lock()
	s.status.Peers = s.roster.Count
	s.status.Conflict = s.roster.Conflict
	s.mu.Unlock()
	return s.overlay.SetPresence(s.roster)
}

func (s *Session) peer(id string, leave bool) *layer.Cursor {
	r := &s.roster
	i := slices.IndexFunc(r.Peers[:r.Count], func(p layer.Cursor) bool { return p.ID == id })
	if leave {
		if i >= 0 {
			r.Count--
			r.Peers[i] = r.Peers[r.Count]
			r.Peers[r.Count] = layer.Cursor{}
		}
		return nil
	}
	if i < 0 {
		if r.Count == len(r.Peers) {
			return nil
		}
		i = r.Count
		r.Count++
		r.Peers[i] = layer.Cursor{ID: id, Name: "Guest"}
	}
	return &r.Peers[i]
}

func (s *Session) reject(ctx context.Context, id string) error {
	s.roster.Conflict = true
	if err := s.refresh(); err != nil {
		return err
	}
	return s.send(ctx, id, "note.conflict", map[string]string{"hash": digest(s.text)})
}

func (s *Session) read(ctx context.Context) (graph.StateCell, string, error) {
	cell, err := s.writer.Read(ctx, s.cell)
	if err != nil {
		return graph.StateCell{}, "", err
	}
	text, ok := decodeText(cell.Value)
	if !cell.Writable || !ok {
		return graph.StateCell{}, "", errors.New("document unavailable or outside room limits")
	}
	return cell, text, nil
}

func (s *Session) receive(ctx context.Context, f relay.Frame) error {
	switch f.Type {
	case "leave":
		s.peer(f.PeerID, true)
		return s.refresh()
	case "join":
		if s.peer(f.PeerID, false) == nil {
			return nil
		}
		if err := s.refresh(); err != nil {
			return err
		}
		return s.send(ctx, f.PeerID, "note.state", map[string]string{"hash": digest(s.text), "text": s.text})
	case "msg":
	default:
		return nil
	}
	switch f.Event {
	case "note.cursor":
		var c pointer
		if !utf8.Valid(f.Data) || json.Unmarshal(f.Data, &c) != nil || !validName(c.Name) || c.X < 0 || c.X > 1 || c.Y < 0 || c.Y > 1 {
			return nil
		}
		if p := s.peer(f.From, false); p != nil {
			p.Name, p.X, p.Y, p.Visible = c.Name, c.X, c.Y, c.Visible
			return s.refresh()
		}
	case "note.edit":
		var msg edit
		if !utf8.Valid(f.Data) || json.Unmarshal(f.Data, &msg) != nil || msg.Text == nil || !validText(*msg.Text) || len(msg.Base) != 64 {
			return nil
		}
		if msg.Base != digest(s.text) || len(s.undo) >= 256 {
			return s.reject(ctx, f.From)
		}
		// Verify twice: the wire base protects the peer, UIA's compare-and-swap
		// protects a local keystroke arriving between the sample and the write.
		cell, text, err := s.read(ctx)
		if err != nil || text != s.text {
			return s.reject(ctx, f.From)
		}
		if *msg.Text != text {
			b, _ := json.Marshal(msg.Text)
			effect, err := s.writer.Write(ctx, graph.Write{Cell: s.cell, Value: b, Expected: &cell.Revision})
			if err != nil {
				return s.reject(ctx, f.From)
			}
			if effect.UndoID == "" {
				return errors.New("missing editor rollback receipt")
			}
			s.undo = append(s.undo, effect.UndoID)
			s.text = *msg.Text
			s.mu.Lock()
			s.status.Edits++
			s.mu.Unlock()
		}
		s.roster.Conflict = false
		if err := s.refresh(); err != nil {
			return err
		}
		return s.send(ctx, f.From, "note.ack", map[string]string{"hash": digest(s.text)})
	case "note.conflict":
		s.roster.Conflict = true
		return s.refresh()
	case "note.state":
		var state struct{ Hash string }
		if json.Unmarshal(f.Data, &state) == nil && len(state.Hash) == 64 && state.Hash != digest(s.text) {
			s.roster.Conflict = true
			return s.refresh()
		}
	}
	return nil
}

func (s *Session) run(ctx context.Context, hwnd uintptr, name string) {
	incoming := make(chan relay.Frame, 8)
	var reader sync.WaitGroup
	reader.Go(func() {
		defer close(incoming)
		for {
			f, err := s.client.Read(ctx)
			if err != nil {
				return
			}
			select {
			case incoming <- f:
			case <-ctx.Done():
				return
			}
		}
	})
	var failure error
	defer func() {
		if failure != nil && ctx.Err() == nil {
			s.mu.Lock()
			s.status.Failure = failure.Error()
			s.mu.Unlock()
		}
		s.cancel()
		_ = s.client.Close()
		reader.Wait()
		_ = s.overlay.Close()
		s.mu.Lock()
		s.status.Connected = false
		s.mu.Unlock()
		close(s.done)
	}()
	cursor := time.NewTicker(time.Second / 24)
	text := time.NewTimer(300 * time.Millisecond)
	defer cursor.Stop()
	defer text.Stop()
	var last pointer
	var sent time.Time
	missed := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.overlay.Done():
			failure = errors.New("editor overlay closed")
			return
		case f, ok := <-incoming:
			if !ok {
				failure = errors.New("room disconnected")
				return
			}
			if failure = s.receive(ctx, f); failure != nil {
				return
			}
			if f.Type == "join" {
				sent = time.Time{}
			}
		case now := <-cursor.C:
			if now.Sub(sent) < 2*time.Second && s.roster.Count == 0 {
				continue
			}
			x, y, ok := caret(hwnd)
			p := pointer{name, x, y, ok}
			if p != last || now.Sub(sent) > 2*time.Second {
				if failure = s.send(ctx, "", "note.cursor", p); failure != nil {
					return
				}
				last, sent = p, now
			}
		case <-text.C:
			_, v, err := s.read(ctx)
			// Space polls from completion so slow COM calls cannot starve room messages.
			text.Reset(300 * time.Millisecond)
			if err != nil {
				missed++
				if missed < 3 {
					continue
				}
				failure = err
				return
			}
			missed = 0
			if v != s.text {
				if failure = s.send(ctx, "", "note.edit", edit{digest(s.text), &v}); failure != nil {
					return
				}
				s.text = v
			}
		}
	}
}
