package cdp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/target"
)

type cdpTargetInfo struct {
	OpenerID        string `json:"openerId,omitempty"`
	CanAccessOpener bool   `json:"canAccessOpener,omitempty"`
	TargetID        string `json:"targetId"`
	Type            string `json:"type"`
	Title           string `json:"title"`
	URL             string `json:"url"`
}

func (ti cdpTargetInfo) asTarget() target.CDPTarget {
	return target.CDPTarget{
		ID: ti.TargetID, OpenerID: ti.OpenerID, CanAccessOpener: ti.CanAccessOpener,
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
	live   atomic.Pointer[liveSession]

	mu       sync.Mutex
	pending  map[int64]chan cdpReply
	closed   bool
	closeErr error

	paused    chan *paused
	events    chan CDPEvent
	done      chan struct{}
	closeOnce sync.Once
}

// DialCDP connects to a Chrome DevTools WebSocket without sending an Origin header.
func DialCDP(ctx context.Context, wsURL string) (*CDPClient, error) {
	u, err := url.Parse(wsURL)
	if err != nil || u.Scheme != "ws" || u.Hostname() != "127.0.0.1" || u.Port() == "" || u.User != nil {
		return nil, errors.New("CDP requires a ws://127.0.0.1:<port> endpoint")
	}
	conn, _, err := websocket.Dial(ctx, wsURL, &websocket.DialOptions{HTTPClient: &http.Client{CheckRedirect: noRedirect}})
	if err != nil {
		return nil, err
	}
	conn.SetReadLimit(256 << 20)

	connCtx, cancel := context.WithCancel(context.Background())
	c := &CDPClient{
		conn:    conn,
		cancel:  cancel,
		pending: make(map[int64]chan cdpReply),
		events:  make(chan CDPEvent, 256),
		paused:  make(chan *paused, 128),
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

func (c *CDPClient) targets(ctx context.Context) ([]cdpTargetInfo, error) {
	var resp struct{ TargetInfos []cdpTargetInfo }
	err := c.Call(ctx, "", "Target.getTargets", nil, &resp)
	return resp.TargetInfos, err
}

func (c *CDPClient) attach(ctx context.Context, id string) (string, error) {
	var resp struct{ SessionID string }
	err := c.Call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": id, "flatten": true}, &resp)
	return resp.SessionID, err
}

func (c *CDPClient) detach(ctx context.Context, sid string) {
	_ = c.Call(ctx, "", "Target.detachFromTarget", map[string]string{"sessionId": sid}, nil)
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

	if err := ctx.Err(); err != nil {
		return err
	}
	// coder/websocket closes the connection if a frame write is cancelled.
	// A request deadline must not prevent other sessions from resuming.
	writeCtx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	err = c.conn.Write(writeCtx, websocket.MessageText, payload)
	cancel()
	if err != nil {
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
	defer func() {
		if ls := c.live.Load(); ls != nil {
			ls.cancel()
		}
		for {
			select {
			case p := <-c.paused:
				p.timer.Stop()
			default:
				close(c.done)
				return
			}
		}
	}()
	const maxFrame = 32 << 20
	for {
		_, reader, err := c.conn.Reader(ctx)
		if err != nil {
			c.failPending(err)
			return
		}
		data, err := io.ReadAll(io.LimitReader(reader, maxFrame+1))
		if err != nil {
			c.failPending(err)
			return
		}
		var msg cdpEnvelope
		if len(data) > maxFrame {
			// CDP replies start with the call ID. Drain an oversized body so
			// the next request and Fetch.disable can use the same connection.
			if _, err := io.Copy(io.Discard, reader); err != nil {
				c.failPending(err)
				return
			}
			first, _, _ := bytes.Cut(data, []byte(","))
			if len(first) > 64 || json.Unmarshal(append(first, '}'), &msg) != nil || msg.ID == 0 {
				c.failPending(errors.New("oversized CDP event"))
				_ = c.conn.CloseNow()
				return
			}
			msg.Error = &cdpError{Code: -1, Message: "response exceeded 32 MiB"}
		} else if json.Unmarshal(data, &msg) != nil {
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
		if msg.Method == "Fetch.requestPaused" {
			c.enqueuePaused(msg.SessionID, msg.Params)
			continue
		}
		if ls := c.live.Load(); ls != nil {
			ls.targetEvent(msg.Method, msg.Params)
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
	if t.Type != "page" && t.Type != "webview" {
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
		"chrome-error://",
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
