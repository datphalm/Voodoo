package electron

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/target"
)

type cdpTargetInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
}

func (ti cdpTargetInfo) asTarget() target.CDPTarget {
	return target.CDPTarget{
		ID:    ti.TargetID,
		Type:  ti.Type,
		Title: ti.Title,
		URL:   ti.URL,
	}
}

type CDPEvent struct {
	SessionID string
	Method    string
	Params    json.RawMessage
}

type cdpRequest struct {
	ID        int64  `json:"id"`
	SessionID string `json:"sessionId,omitempty"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *cdpError) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("CDP %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("CDP %d: %s", e.Code, e.Message)
}

type cdpEnvelope struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
}

type cdpReply struct {
	result json.RawMessage
	err    error
}

type CDPClient struct {
	conn   *websocket.Conn
	cancel context.CancelFunc
	nextID atomic.Int64

	mu       sync.Mutex
	pending  map[int64]chan cdpReply
	closed   bool
	closeErr error

	events    chan CDPEvent
	done      chan struct{}
	closeOnce sync.Once
}

// DialCDP connects to a Chrome DevTools WebSocket without sending an Origin header.
func DialCDP(ctx context.Context, wsURL string) (*CDPClient, error) {
	conn, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(32 << 20)

	connCtx, cancel := context.WithCancel(context.Background())
	c := &CDPClient{
		conn:    conn,
		cancel:  cancel,
		pending: make(map[int64]chan cdpReply),
		events:  make(chan CDPEvent, 256),
		done:    make(chan struct{}),
	}
	go c.readLoop(connCtx)
	return c, nil
}

func (c *CDPClient) Events() <-chan CDPEvent {
	return c.events
}

func (c *CDPClient) Done() <-chan struct{} {
	return c.done
}

func (c *CDPClient) Close() error {
	var err error
	c.closeOnce.Do(func() {
		c.cancel()
		err = c.conn.Close(websocket.StatusNormalClosure, "")
		c.failPending(errors.New("cdp connection closed"))
	})
	return err
}

func (c *CDPClient) Call(ctx context.Context, sessionID, method string, params, out any) error {
	id := c.nextID.Add(1)
	payload, err := json.Marshal(cdpRequest{
		ID:        id,
		SessionID: sessionID,
		Method:    method,
		Params:    params,
	})
	if err != nil {
		return err
	}

	replyCh := make(chan cdpReply, 1)
	c.mu.Lock()
	if c.closed {
		err := c.closedErrLocked()
		c.mu.Unlock()
		return err
	}
	c.pending[id] = replyCh
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	if err := c.conn.Write(ctx, websocket.MessageText, payload); err != nil {
		return err
	}

	select {
	case rep := <-replyCh:
		if rep.err != nil {
			return rep.err
		}
		if out != nil && len(rep.result) > 0 {
			return json.Unmarshal(rep.result, out)
		}
		return nil
	case <-c.done:
		c.mu.Lock()
		err := c.closedErrLocked()
		c.mu.Unlock()
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (c *CDPClient) closedErrLocked() error {
	if c.closeErr != nil {
		return c.closeErr
	}
	return errors.New("cdp connection closed")
}

func (c *CDPClient) readLoop(ctx context.Context) {
	defer close(c.done)
	for {
		_, data, err := c.conn.Read(ctx)
		if err != nil {
			c.failPending(err)
			return
		}
		var msg cdpEnvelope
		if json.Unmarshal(data, &msg) != nil {
			continue
		}
		if msg.ID != 0 {
			c.mu.Lock()
			ch := c.pending[msg.ID]
			delete(c.pending, msg.ID)
			c.mu.Unlock()
			if ch != nil {
				var repErr error
				if msg.Error != nil {
					repErr = msg.Error
				}
				ch <- cdpReply{result: msg.Result, err: repErr}
			}
			continue
		}
		if msg.Method != "" {
			ev := CDPEvent{
				SessionID: msg.SessionID,
				Method:    msg.Method,
				Params:    msg.Params,
			}
			select {
			case c.events <- ev:
			default:
			}
		}
	}
}

func (c *CDPClient) failPending(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.closeErr = err
	for id, ch := range c.pending {
		ch <- cdpReply{err: err}
		delete(c.pending, id)
	}
	c.mu.Unlock()
}

func evalScript(ctx context.Context, c *CDPClient, sessionID, expr string, out any) error {
	var resp struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text       string `json:"text"`
			LineNumber int    `json:"lineNumber"`
			ColumnNum  int    `json:"columnNumber"`
			URL        string `json:"url"`
			Exception  *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}
	err := c.Call(ctx, sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"awaitPromise":  true,
		"returnByValue": true,
	}, &resp)
	if err != nil {
		return err
	}
	if ex := resp.ExceptionDetails; ex != nil {
		msg := ex.Text
		if ex.Exception != nil && ex.Exception.Description != "" {
			msg = ex.Exception.Description
		}
		if ex.URL != "" {
			return fmt.Errorf("%s (%s:%d:%d)", msg, ex.URL, ex.LineNumber+1, ex.ColumnNum+1)
		}
		return fmt.Errorf("%s (line %d:%d)", msg, ex.LineNumber+1, ex.ColumnNum+1)
	}
	if out != nil && len(resp.Result.Value) > 0 && string(resp.Result.Value) != "null" {
		return json.Unmarshal(resp.Result.Value, out)
	}
	return nil
}

func evalScriptWithRetry(ctx context.Context, c *CDPClient, sessionID, expr string, out any, maxAttempts int) error {
	for attempt := 0; attempt < maxAttempts; attempt++ {
		err := evalScript(ctx, c, sessionID, expr, out)
		if err == nil {
			return nil
		}
		msg := err.Error()
		if attempt+1 < maxAttempts && (strings.Contains(msg, "Execution context was destroyed") || strings.Contains(msg, "Cannot find context")) {
			select {
			case <-time.After(120 * time.Millisecond):
				continue
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return err
	}
	return nil
}

func isEligiblePageTarget(t target.CDPTarget) bool {
	if t.Type != "page" {
		return false
	}
	raw := strings.TrimSpace(t.URL)
	if raw == "" || strings.EqualFold(raw, "about:blank") {
		return false
	}
	lower := strings.ToLower(raw)
	for _, prefix := range []string{
		"devtools://",
		"chrome-devtools://",
		"chrome://",
		"chrome-extension://",
		"edge://",
		"about:",
		"view-source:",
		"data:text/html,chromewebdata",
	} {
		if strings.HasPrefix(lower, prefix) {
			return false
		}
	}

	pathLower := lower
	if parsed, err := url.Parse(lower); err == nil && parsed.Path != "" {
		pathLower = parsed.Path
	} else {
		if idx := strings.IndexAny(pathLower, "?#"); idx >= 0 {
			pathLower = pathLower[:idx]
		}
	}
	pathLower = strings.ReplaceAll(pathLower, `\`, "/")
	for _, marker := range []string{"/splash/", "/splash.html", "/splashscreen", "/updater.html", "/update.html"} {
		if strings.Contains(pathLower, marker) {
			return false
		}
	}
	if strings.HasPrefix(lower, "file://") && strings.EqualFold(strings.TrimSpace(t.Title), "discord updater") {
		return false
	}
	return true
}
