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

	"voodoo/internal/runtime"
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
	mod    string
	binary *BinaryRule
	target.Intercept
	pattern, replace *regexp.Regexp
	enabled          atomic.Bool
	hits             atomic.Uint64
}
type interceptor struct {
	client   *CDPClient
	rules    atomic.Pointer[[]*rule]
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
	compiled := make([]*rule, 0, len(rules))
	for _, r := range rules {
		x, err := compileRule(r, sc)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, x)
	}
	f.rules.Store(&compiled)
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

func compileRule(r target.Intercept, sc *sidecar.Info) (*rule, error) {
	pattern, replace, err := r.Compile()
	if err != nil {
		return nil, err
	}
	if r.Sandbox != "" && sc == nil {
		return nil, errors.New("sandbox requires a running Sidecar")
	}
	x := &rule{Intercept: r, pattern: pattern, replace: replace}
	x.enabled.Store(true)
	return x, nil
}

func (f *interceptor) setRules(ctx context.Context, rules []*rule) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	old := f.rules.Swap(&rules)
	if err := f.configureAll(ctx); err != nil {
		f.rules.Store(old)
		repair, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		return errors.Join(err, f.configureAll(repair))
	}
	return nil
}

func (f *interceptor) configureAll(ctx context.Context) error {
	var err error
	f.sessions.Range(func(sid, _ any) bool {
		err = f.configure(ctx, sid.(string))
		return err == nil
	})
	return err
}

func (f *interceptor) attach(ctx context.Context, sid string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sessions.Store(sid, struct{}{})
	return f.configure(ctx, sid)
}
func (f *interceptor) configure(ctx context.Context, sid string) error {
	patterns := make([]map[string]string, 0, len(*f.rules.Load()))
	for _, r := range *f.rules.Load() {
		if r.enabled.Load() {
			add := func(kind string) {
				patterns = append(patterns, map[string]string{"urlPattern": strings.ReplaceAll(r.URL, "?", "\\?"), "resourceType": kind, "requestStage": r.Stage})
			}
			add(r.ResourceType)
			if r.ResourceType == "Fetch" {
				add("XHR")
			} else if r.ResourceType == "XHR" {
				add("Fetch")
			}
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
	var body []byte
	var headers []header
	var hit []*rule
	read := false
	for _, r := range *f.rules.Load() {
		sameType := r.ResourceType == p.ResourceType || (r.ResourceType == "Fetch" || r.ResourceType == "XHR") && (p.ResourceType == "Fetch" || p.ResourceType == "XHR")
		if !r.enabled.Load() || !sameType || (r.Stage == "Request") != (p.ResponseStatusCode == 0) || !r.pattern.MatchString(p.Request.URL) {
			continue
		}
		if code == 0 {
			code = 200
			body = r.Body
			if r.Sandbox != "" {
				body, err = sidecar.SandboxTime(ctx, f.sc, u.Query().Get("offset"))
				if err != nil {
					return
				}
			}
			headers = []header{{"Content-Type", r.ContentType}, {"Cache-Control", "no-store"}}
			hit = append(hit, r)
			break
		}
		if !read {
			for _, h := range p.ResponseHeaders {
				switch strings.ToLower(h.Name) {
				case "content-length":
					if n, err := strconv.ParseInt(strings.TrimSpace(h.Value), 10, 64); err != nil || n < 0 || n > target.MaxInterceptBody {
						return
					}
				case "content-encoding", "transfer-encoding", "etag", "content-md5", "digest":
				default:
					headers = append(headers, h)
				}
			}
			body, err = f.response(ctx, p)
			if err != nil {
				return
			}
			read = true
		}
		if ctx.Err() != nil {
			return
		}
		var next []byte
		if r.binary != nil {
			next, err = r.binary.transform(body)
		} else {
			next, err = runtime.RewriteBody(body, r.Intercept, r.replace)
		}
		if err != nil {
			return
		}
		if next == nil {
			if r.binary != nil {
				r.hits.Add(1)
			}
			continue
		}
		if r.ContentType != "" {
			for i := range headers {
				if strings.EqualFold(headers[i].Name, "content-type") {
					headers[i].Value = r.ContentType
				}
			}
		}
		body = next
		hit = append(hit, r)
	}
	if len(hit) == 0 || ctx.Err() != nil || len(body) > target.MaxInterceptBody {
		return
	}
	params := map[string]any{"requestId": p.RequestID, "responseCode": code, "responseHeaders": headers, "body": base64.StdEncoding.EncodeToString(body)}
	if !p.timer.Stop() {
		return
	}
	if err := f.client.Call(ctx, p.sid, "Fetch.fulfillRequest", params, nil); err != nil {
		f.client.resume(p)
		return
	}
	for _, r := range hit {
		r.hits.Add(1)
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

type InterceptStatus struct {
	Mod     string `json:"mod,omitempty"`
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
	status, err := f.manage(req.Context(), req.URL.Query().Get("action"), req.URL.Query().Get("name"))
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(status)
}

func (f *interceptor) manage(ctx context.Context, action, name string) ([]InterceptStatus, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if action != "list" && action != "enable" && action != "disable" {
		return nil, errors.New("invalid action")
	}
	var status []InterceptStatus
	before := make(map[*rule]bool)
	for _, r := range *f.rules.Load() {
		if name != "" && name != r.Name && name != r.mod+"/"+r.Name {
			continue
		}
		if action != "list" {
			before[r] = r.enabled.Swap(action == "enable")
		}
		status = append(status, InterceptStatus{Name: r.Name, Mod: r.mod, Enabled: r.enabled.Load(), Hits: r.hits.Load()})
	}
	if len(status) == 0 {
		return nil, errors.New("unknown intercept")
	}
	if action != "list" {
		if err := f.configureAll(ctx); err != nil {
			for r, enabled := range before {
				r.enabled.Store(enabled)
			}
			repair, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			return nil, errors.Join(err, f.configureAll(repair))
		}
	}
	return status, nil
}

func ManageIntercepts(ctx context.Context, app target.App, isolated bool, action, name string) ([]InterceptStatus, error) {
	s, ok := target.LoadSessions()[target.SessionKey(app.ID, isolated || app.RequiresIsolation())]
	if !ok || !validKeeper(s) {
		return nil, errors.New("no active keeper")
	}
	if s.Managed {
		return managedIntercepts(ctx, s, action, name)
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
