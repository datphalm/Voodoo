package cdp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

const pauseTimeout = 2 * time.Second

type paused struct {
	RequestID, ResourceType, ResponseErrorReason string
	Request                                      struct{ URL, Method string }
	ResponseStatusCode                           int
	ResponseHeaders                              []header
	sid                                          string
	deadline                                     time.Time
	timer                                        *time.Timer
}
type header struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

type rule struct {
	target.Intercept
	pattern, replace *regexp.Regexp
	enabled          atomic.Bool
	hits             atomic.Uint64
}
type interceptor struct {
	client   *CDPClient
	rules    []*rule
	sc       *sidecar.Info
	cdpPort  string
	mu       sync.Mutex
	sessions sync.Map
}

func newInterceptor(ls *liveSession, rules []target.Intercept, wsURL string, sc *sidecar.Info) (*interceptor, error) {
	u, err := url.Parse(wsURL)
	if err != nil {
		return nil, err
	}
	f := &interceptor{client: ls.client, sc: sc, cdpPort: u.Port()}
	for _, r := range rules {
		pattern, replace, err := r.Compile()
		if err != nil {
			return nil, err
		}
		if r.Sandbox != "" && sc == nil {
			return nil, errors.New("sandbox requires a running Sidecar")
		}
		x := &rule{Intercept: r, pattern: pattern, replace: replace}
		x.enabled.Store(true)
		f.rules = append(f.rules, x)
	}
	for range 8 {
		ls.wg.Go(func() {
			for {
				select {
				case <-ls.ctx.Done():
					return
				case <-ls.client.Done():
					return
				case p := <-ls.client.paused:
					f.handle(ls.ctx, p)
				}
			}
		})
	}
	return f, nil
}

func (f *interceptor) attach(ctx context.Context, sid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions.Store(sid, struct{}{})
	return f.configure(ctx, sid)
}
func (f *interceptor) configure(ctx context.Context, sid string) error {
	patterns := make([]map[string]string, 0, len(f.rules))
	for _, r := range f.rules {
		if r.enabled.Load() {
			patterns = append(patterns, map[string]string{"urlPattern": strings.ReplaceAll(r.URL, "?", "\\?"), "resourceType": r.ResourceType, "requestStage": r.Stage})
		}
	}
	if len(patterns) == 0 {
		return f.client.Call(ctx, sid, "Fetch.disable", nil, nil)
	}
	return f.client.Call(ctx, sid, "Fetch.enable", map[string]any{"patterns": patterns}, nil)
}

func (f *interceptor) close() {
	f.mu.Lock()
	defer f.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	var wg sync.WaitGroup
	f.sessions.Range(func(sid, _ any) bool {
		wg.Go(func() { _ = f.client.Call(ctx, sid.(string), "Fetch.disable", nil, nil) })
		return true
	})
	wg.Wait()
	f.sessions.Clear()
}

// A paused request cannot share the lossy telemetry queue. The timer includes
// queue time and sends a one-way command so it never waits on the reader.
func (c *CDPClient) enqueuePaused(sid string, data json.RawMessage) {
	p := &paused{sid: sid, deadline: time.Now().Add(pauseTimeout)}
	if err := json.Unmarshal(data, p); err != nil || p.RequestID == "" {
		if p.RequestID != "" {
			c.resume(p)
		}
		return
	}
	p.timer = time.AfterFunc(time.Until(p.deadline), func() { c.resume(p) })
	select {
	case c.paused <- p:
	default:
		if p.timer.Stop() {
			c.resume(p)
		}
	}
}
func (c *CDPClient) resume(p *paused) {
	ctx, cancel := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancel()
	msg, _ := json.Marshal(cdpRequest{ID: c.nextID.Add(1), SessionID: p.sid, Method: "Fetch.continueRequest", Params: map[string]string{"requestId": p.RequestID}})
	_ = c.conn.Write(ctx, websocket.MessageText, msg)
}

func (f *interceptor) handle(parent context.Context, p *paused) {
	defer func() {
		if p.timer.Stop() {
			f.client.resume(p)
		}
	}()
	if parent.Err() != nil || time.Until(p.deadline) < 150*time.Millisecond || p.ResponseErrorReason != "" || p.Request.Method == "HEAD" || p.Request.Method == "OPTIONS" {
		return
	}
	code := p.ResponseStatusCode
	if code != 0 && (code < 200 || code == 204 || code == 205 || (code >= 300 && code < 400)) {
		return
	}
	u, err := url.Parse(p.Request.URL)
	if err != nil || u.User != nil {
		return
	}
	// Do not trust Host spelling, localhost aliases, or DNS when excluding our ports.
	port := u.Port()
	if port != "" && (port == f.cdpPort || (f.sc != nil && port == strconv.Itoa(f.sc.Port))) {
		return
	}
	ctx, cancel := context.WithDeadline(parent, p.deadline.Add(-100*time.Millisecond))
	defer cancel()
	for _, r := range f.rules {
		// Chromium may label window.fetch as XHR even for an explicit Fetch pattern.
		sameType := r.ResourceType == p.ResourceType || ((r.ResourceType == "Fetch" || r.ResourceType == "XHR") && (p.ResourceType == "Fetch" || p.ResourceType == "XHR"))
		if !r.enabled.Load() || !sameType || (r.Stage == "Request") != (code == 0) || !r.pattern.MatchString(p.Request.URL) {
			continue
		}
		body := r.Body
		headers := []header{{"Content-Type", r.ContentType}, {"Cache-Control", "no-store"}}
		if code == 0 {
			code = 200
			if r.Sandbox != "" {
				body, err = sidecar.SandboxTime(ctx, f.sc, u.Query().Get("offset"))
				if err != nil {
					return
				}
			}
		} else {
			headers = headers[:0]
			for _, h := range p.ResponseHeaders {
				switch strings.ToLower(h.Name) {
				case "content-length":
					if n, err := strconv.ParseInt(strings.TrimSpace(h.Value), 10, 64); err != nil || n < 0 || n > target.MaxInterceptBody {
						return
					}
				case "content-encoding", "transfer-encoding", "etag", "content-md5", "digest":
				case "content-type":
					if r.ContentType != "" {
						h.Value = r.ContentType
					}
					headers = append(headers, h)
				default:
					headers = append(headers, h)
				}
			}
			body, err = f.response(ctx, p)
			if err != nil {
				return
			}
			if ctx.Err() != nil {
				return
			}
			body = r.rewrite(body)
			if body == nil {
				return
			}
		}
		if ctx.Err() != nil || len(body) > target.MaxInterceptBody {
			return
		}
		params := map[string]any{"requestId": p.RequestID, "responseCode": code, "responseHeaders": headers, "body": base64.StdEncoding.EncodeToString(body)}
		if !p.timer.Stop() {
			return
		}
		if err := f.client.Call(ctx, p.sid, "Fetch.fulfillRequest", params, nil); err != nil {
			f.client.resume(p)
		} else {
			r.hits.Add(1)
		}
		return
	}
}

func (f *interceptor) response(ctx context.Context, p *paused) ([]byte, error) {
	var resp struct {
		Body          string
		Base64Encoded bool
	}
	if err := f.client.Call(ctx, p.sid, "Fetch.getResponseBody", map[string]string{"requestId": p.RequestID}, &resp); err != nil {
		return nil, err
	}
	n := len(resp.Body)
	if resp.Base64Encoded {
		if n <= base64.StdEncoding.EncodedLen(target.MaxInterceptBody) {
			b, err := base64.StdEncoding.DecodeString(resp.Body)
			if len(b) <= target.MaxInterceptBody {
				return b, err
			}
		}
	} else if n <= target.MaxInterceptBody {
		return []byte(resp.Body), nil
	}
	return nil, errors.New("intercept body exceeds 10 MiB")
}

func (r *rule) rewrite(body []byte) []byte {
	from, to := []byte(r.ReplaceFrom), []byte(r.ReplaceTo)
	if r.replace == nil {
		n := bytes.Count(body, from)
		if n == 0 || int64(len(body))+int64(n)*int64(len(to)-len(from)) > target.MaxInterceptBody {
			return nil
		}
		return bytes.ReplaceAll(body, from, to)
	}
	// Cap match bookkeeping before expanding a replacement thousands of times.
	spans := r.replace.FindAllIndex(body, 4097)
	if len(spans) == 0 || len(spans) > 4096 {
		return nil
	}
	size := len(body)
	for _, span := range spans {
		size += len(to) - (span[1] - span[0])
		if size > target.MaxInterceptBody {
			return nil
		}
	}
	out := make([]byte, 0, size)
	offset := 0
	for _, span := range spans {
		out = append(out, body[offset:span[0]]...)
		out = append(out, to...)
		offset = span[1]
	}
	return append(out, body[offset:]...)
}

type InterceptStatus struct {
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Hits    uint64 `json:"hits"`
}

func (ls *liveSession) manage(w http.ResponseWriter, req *http.Request) {
	f := ls.fetch
	if f == nil {
		http.Error(w, "no intercepts in the active mod", 400)
		return
	}
	action, name := req.URL.Query().Get("action"), req.URL.Query().Get("name")
	f.mu.Lock()
	defer f.mu.Unlock()
	var status []InterceptStatus
	for _, r := range f.rules {
		if name != "" && name != r.Name {
			continue
		}
		switch action {
		case "list":
		case "enable", "disable":
			r.enabled.Store(action == "enable")
		default:
			http.Error(w, "invalid action", 400)
			return
		}
		status = append(status, InterceptStatus{r.Name, r.enabled.Load(), r.hits.Load()})
	}
	if len(status) == 0 {
		http.Error(w, "unknown intercept", 404)
		return
	}
	if action != "list" {
		ctx, cancel := context.WithTimeout(req.Context(), time.Second)
		defer cancel()
		var err error
		f.sessions.Range(func(sid, _ any) bool {
			err = f.configure(ctx, sid.(string))
			return err == nil
		})
		if err != nil {
			http.Error(w, err.Error(), 502)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func ManageIntercepts(ctx context.Context, app target.App, isolated bool, action, name string) ([]InterceptStatus, error) {
	s, ok := target.LoadSessions()[target.SessionKey(app.ID, isolated || app.RequiresIsolation())]
	if !ok || !validKeeper(s) {
		return nil, errors.New("no active keeper")
	}
	params := url.Values{"action": {action}, "name": {name}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+s.KeeperAddr+"/intercepts?"+params.Encode(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Voodoo-Token", s.KeeperToken)
	resp, err := keeperHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("manage intercepts: %s", bytes.TrimSpace(b))
	}
	var status []InterceptStatus
	err = json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&status)
	return status, err
}
