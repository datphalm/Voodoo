package studio

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/sandbox"
)

type Event struct {
	Sequence   uint64          `json:"sequence"`
	Kind       string          `json:"kind"`
	Target     string          `json:"target,omitempty"`
	Name       string          `json:"name"`
	Status     string          `json:"status,omitempty"`
	Data       json.RawMessage `json:"data,omitempty"`
	At         time.Time       `json:"at"`
	DurationMS float64         `json:"durationMs,omitempty"`
}

// Browser WebSockets cannot send an Authorization header. Exchange the bearer
// over HTTP for a single-use subprotocol credential, never put it in a URL.
func (s *Server) ticket(w http.ResponseWriter) {
	token := secret()
	now := time.Now()
	s.mu.Lock()
	if s.ctx.Err() != nil {
		s.mu.Unlock()
		http.Error(w, "studio is closing", http.StatusServiceUnavailable)
		return
	}
	for k, expiry := range s.tickets {
		if !now.Before(expiry) {
			delete(s.tickets, k)
		}
	}
	if len(s.tickets) >= 32 {
		s.mu.Unlock()
		http.Error(w, "too many pending tickets", http.StatusTooManyRequests)
		return
	}
	s.tickets[token] = now.Add(10 * time.Second)
	s.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"ticket": token})
}

func (s *Server) consumeTicket(r *http.Request) bool {
	protocols := r.Header.Values("Sec-WebSocket-Protocol")
	if r.Header.Get("Origin") != s.URL || len(protocols) != 1 {
		return false
	}
	name, value, ok := strings.Cut(protocols[0], ",")
	if !ok || strings.TrimSpace(name) != "voodoo.events" {
		return false
	}
	token, ok := strings.CutPrefix(strings.TrimSpace(value), "ticket.")
	if !ok {
		return false
	}
	s.mu.Lock()
	expiry := s.tickets[token]
	delete(s.tickets, token)
	s.mu.Unlock()
	return time.Now().Before(expiry)
}

// Only the host-assigned identity and sequence of a driver event enter
// history. Even a valid driver notification may carry sensitive values.
func busPreview(topic string, data json.RawMessage) (json.RawMessage, error) {
	if len(data) == 0 {
		return nil, nil
	}
	switch topic {
	case "native.rollback", "vm.mutate", "vm.watch", "gfx.swap", "net.trace":
		var summary struct {
			Sequence uint64 `json:"sequence"`
			Driver   string `json:"driver,omitempty"`
			Event    string `json:"event,omitempty"`
		}
		if err := json.Unmarshal(data, &summary); err != nil {
			return nil, err
		}
		driver, _, _ := strings.Cut(topic, ".")
		if summary.Driver != driver || summary.Event != topic {
			summary.Driver, summary.Event = "", ""
		}
		return json.Marshal(summary)
	}
	return sandbox.RedactJSON(data)
}

// Publish snapshots the event before returning. Slow observers are detached
// rather than applying backpressure to the target or its bus.
func (s *Server) Publish(e Event) {
	if s.ctx.Err() != nil || len(e.Data) > 64<<10 || len(e.Name) > 1024 || len(e.Target) > 512 || len(e.Status) > 128 {
		return
	}
	switch e.Kind {
	case "mcp", "studio":
		e.Data = nil
	case "bus":
		if strings.Contains(e.Name, s.Token) || strings.Contains(e.Status, s.Token) || bytes.Contains(e.Data, []byte(s.Token)) {
			return
		}
		preview, err := busPreview(e.Name, e.Data)
		if err != nil {
			return
		}
		e.Data = preview
		e.Name, e.Status = sandbox.Redact(e.Name), sandbox.Redact(e.Status)
	case "wire":
	default:
		return
	}
	if e.At.IsZero() {
		e.At = time.Now().UTC()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return
	}
	e.Sequence = s.sequence + 1
	data, err := json.Marshal(e)
	if err != nil || len(data) > 64<<10 || bytes.Contains(data, []byte(s.Token)) {
		return
	}
	s.sequence = e.Sequence
	s.history = append(s.history, data)
	s.historyBytes += len(data)
	for len(s.history) > 256 || s.historyBytes > 2<<20 {
		s.historyBytes -= len(s.history[0])
		s.history[0] = nil
		s.history = s.history[1:]
	}
	for ch, cancel := range s.clients {
		if cancel == nil {
			continue
		}
		select {
		case ch <- data:
		default:
			cancel()
			s.clients[ch] = nil
		}
	}
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	ch := make(chan []byte, 64)
	s.mu.Lock()
	if len(s.clients) >= 16 {
		s.mu.Unlock()
		http.Error(w, "too many subscribers", http.StatusTooManyRequests)
		return
	}
	history := slices.Clone(s.history)
	ctx, cancel := context.WithCancel(s.ctx)
	s.clients[ch] = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		delete(s.clients, ch)
		s.mu.Unlock()
	}()
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"voodoo.events"}})
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(1024)
	ctx = conn.CloseRead(ctx)
	write := func(frame []byte) error {
		timeout, stop := context.WithTimeout(ctx, 2*time.Second)
		defer stop()
		return conn.Write(timeout, websocket.MessageText, frame)
	}
	for _, frame := range history {
		if write(frame) != nil {
			return
		}
	}
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-ch:
			if write(frame) != nil {
				return
			}
		}
	}
}
