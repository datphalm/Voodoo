package cdp

import (
	"context"
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"

	"voodoo/internal/target"
)

//go:embed inspect.js
var inspectJS string

const (
	maxCapturedHTTP     = 50
	maxCapturedWS       = 50
	maxCapturedConsole  = 80
	maxEvalJSONBytes    = 16 * 1024
	maxBodyPreviewRunes = 240
)

type pageSession struct {
	attach     *target.AttachResult
	client     *CDPClient
	sessionID  string
	page       target.CDPTarget
	otherPages []target.CDPTarget
}

func (ps *pageSession) close() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	ps.client.detach(ctx, ps.sessionID)
	_ = ps.client.Close()
}

func (d *Runtime) Inspect(ctx context.Context, app target.App, opts target.InspectOptions) (*target.InspectResult, error) {
	if !opts.DOM && !opts.Globals && !opts.Modules && !opts.Net && !opts.Console {
		opts.DOM = true
		opts.Globals = true
		opts.Modules = true
	}

	start := time.Now()
	ps, err := d.openPageSession(ctx, app, opts.Attach, opts.Target)
	if err != nil {
		return nil, err
	}
	defer ps.close()

	res := &target.InspectResult{
		AppID:      app.ID,
		Isolated:   ps.attach.Isolated,
		PID:        ps.attach.PID,
		Port:       ps.attach.Port,
		Page:       ps.page,
		OtherPages: ps.otherPages,
	}

	if opts.DOM || opts.Globals || opts.Modules {
		probeArgs, err := json.Marshal(struct {
			DOM      bool   `json:"dom"`
			Globals  bool   `json:"globals"`
			Modules  bool   `json:"modules"`
			Selector string `json:"selector,omitempty"`
			Depth    int    `json:"depth,omitempty"`
		}{
			DOM:      opts.DOM,
			Globals:  opts.Globals,
			Modules:  opts.Modules,
			Selector: opts.Selector,
			Depth:    opts.Depth,
		})
		if err != nil {
			return nil, err
		}
		expr := fmt.Sprintf("(%s)(%s)", strings.TrimSpace(inspectJS), string(probeArgs))
		var jsRes struct {
			DOM     *target.DOMSummary     `json:"dom"`
			Runtime *target.RuntimeSummary `json:"runtime"`
		}
		if err := evalScriptWithRetry(ctx, ps.client, ps.sessionID, expr, &jsRes, 2); err != nil {
			return nil, fmt.Errorf("runtime probe failed: %w", err)
		}
		res.DOM = jsRes.DOM
		res.Runtime = jsRes.Runtime
	}

	if opts.Net || opts.Console {
		dur := opts.Duration
		if dur <= 0 {
			if opts.Net {
				dur = 5 * time.Second
			} else {
				dur = 3 * time.Second
			}
		}
		netSum, conSum, err := captureSessionEvents(ctx, ps.client, ps.sessionID, dur, opts.Net, opts.Console)
		if err != nil {
			return nil, err
		}
		res.Network = netSum
		res.Console = conSum
	}

	res.ElapsedMs = float64(time.Since(start).Microseconds()) / 1000.0
	return res, nil
}

func (d *Runtime) Eval(ctx context.Context, app target.App, opts target.EvalOptions) (*target.EvalResult, error) {
	expr := strings.TrimSpace(opts.Expression)
	if expr == "" {
		return nil, errors.New("expression is required")
	}

	start := time.Now()
	ps, err := d.openPageSession(ctx, app, opts.Attach, opts.Target)
	if err != nil {
		return nil, err
	}
	defer ps.close()

	wrappedExpr := fmt.Sprintf("(%s)(null, async () => (\n%s\n))", strings.TrimSpace(inspectJS), expr)
	var out struct {
		Type      string
		Value     json.RawMessage
		Truncated bool
	}
	err = evalScriptWithRetry(ctx, ps.client, ps.sessionID, wrappedExpr, &out, 2)
	if err != nil && strings.Contains(err.Error(), "SyntaxError") {
		wrappedStmt := fmt.Sprintf("(%s)(null, async () => {\n%s\n})", strings.TrimSpace(inspectJS), expr)
		err = evalScriptWithRetry(ctx, ps.client, ps.sessionID, wrappedStmt, &out, 2)
	}
	if err != nil {
		return nil, err
	}

	if len(out.Value) > maxEvalJSONBytes {
		out.Truncated = true
		// Size the escaped preview, since one input byte can expand to six.
		for n := maxEvalJSONBytes - 5; ; n /= 2 {
			clipped, _ := json.Marshal(string(out.Value[:n]) + "...")
			if len(clipped) <= maxEvalJSONBytes {
				out.Value = clipped
				break
			}
		}
	}
	if out.Type == "" {
		out.Type = "undefined"
	}

	return &target.EvalResult{
		AppID:     app.ID,
		Isolated:  ps.attach.Isolated,
		PID:       ps.attach.PID,
		Port:      ps.attach.Port,
		Page:      ps.page,
		Type:      out.Type,
		Value:     out.Value,
		Truncated: out.Truncated,
		ElapsedMs: float64(time.Since(start).Microseconds()) / 1000.0,
	}, nil
}

func (d *Runtime) openPageSession(ctx context.Context, app target.App, attachOpts target.AttachOptions, targetFilter string) (*pageSession, error) {
	if attachOpts.Tab != "" {
		targetFilter = attachOpts.Tab
	}
	attachRes, err := d.resolveAttach(ctx, app, attachOpts, true)
	if err != nil {
		return nil, err
	}

	if attachOpts.URL != "" && len(attachRes.Targets) == 1 {
		targetFilter = attachRes.Targets[0].ID
	}
	client, err := DialCDP(ctx, attachRes.BrowserWSURL)
	if err != nil {
		return nil, err
	}

	if err := client.Call(ctx, "", "Target.setDiscoverTargets", map[string]any{"discover": true}, nil); err != nil {
		_ = client.Close()
		return nil, err
	}

	timeout := attachOpts.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	matches, err := waitEligiblePages(ctx, client, targetFilter, timeout, attachRes.Isolated && app.ID == "chrome")
	if err != nil {
		_ = client.Close()
		return nil, err
	}

	if attachOpts.Tab != "" && len(matches) != 1 {
		_ = client.Close()
		return nil, fmt.Errorf("--tab %q matched %d pages; use the full target ID", attachOpts.Tab, len(matches))
	}
	chosen := matches[0]
	var others []target.CDPTarget
	if len(matches) > 1 {
		others = matches[1:]
	}

	sid, err := client.attach(ctx, chosen.ID)
	if err != nil {
		_ = client.Close()
		return nil, fmt.Errorf("attach to page %s: %w", chosen.ID, err)
	}

	// Never modify Page.setBypassCSP or doc scripts here so active _keep mods stay intact.
	return &pageSession{
		attach:     attachRes,
		client:     client,
		sessionID:  sid,
		page:       chosen,
		otherPages: others,
	}, nil
}

func waitEligiblePages(ctx context.Context, client *CDPClient, filter string, timeout time.Duration, isolatedChrome bool) ([]target.CDPTarget, error) {
	filterLower := strings.ToLower(strings.TrimSpace(filter))
	collect := func() []target.CDPTarget {
		infos, _ := client.targets(ctx)
		var out []target.CDPTarget
		for _, ti := range infos {
			t := ti.asTarget()
			if !isEligiblePageTarget(t) && !(t.Type == "page" && t.URL == "about:blank" && filterLower != "") && !selectedRunner(t, filter, isolatedChrome) {
				continue
			}
			if !tabMatches(t, filterLower) {
				continue
			}
			out = append(out, t)
		}
		sort.SliceStable(out, func(i, j int) bool {
			return pageRank(out[i]) > pageRank(out[j])
		})
		return out
	}

	if pages := collect(); len(pages) > 0 {
		return pages, nil
	}

	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	for {
		select {
		case <-deadline.C:
			if filterLower != "" {
				return nil, fmt.Errorf("no eligible page target matching %q after %s", filter, timeout)
			}
			return nil, fmt.Errorf("no eligible page target ready after %s", timeout)
		case <-client.Done():
			return nil, errors.New("browser CDP WebSocket closed while waiting for page target")
		case <-ctx.Done():
			return nil, ctx.Err()
		case ev := <-client.Events():
			if ev.Method == "Target.targetCreated" || ev.Method == "Target.targetInfoChanged" {
				if pages := collect(); len(pages) > 0 {
					return pages, nil
				}
			}
		}
	}
}

func pageRank(t target.CDPTarget) int {
	lower := strings.ToLower(t.URL)
	switch {
	case strings.HasPrefix(lower, "https://") || strings.HasPrefix(lower, "http://"):
		return 3
	case strings.HasPrefix(lower, "file://"):
		return 2
	default:
		return 1
	}
}

type trackedHTTP struct {
	id       string
	ex       target.HTTPExchange
	startTS  float64
	finished bool
	ignored  bool
}

func captureSessionEvents(ctx context.Context, client *CDPClient, sid string, dur time.Duration, wantNet, wantConsole bool) (*target.NetSummary, *target.ConsoleSummary, error) {
	if wantNet {
		if err := client.Call(ctx, sid, "Network.enable", map[string]any{
			"maxPostDataSize":       4096,
			"maxResourceBufferSize": 65536,
			"maxTotalBufferSize":    1048576,
		}, nil); err != nil {
			return nil, nil, fmt.Errorf("Network.enable failed: %w", err)
		}
	}
	if wantConsole {
		if err := client.Call(ctx, sid, "Runtime.enable", nil, nil); err != nil {
			return nil, nil, fmt.Errorf("Runtime.enable failed: %w", err)
		}
	}

	httpByID := make(map[string]*trackedHTTP)
	var httpOrder []*trackedHTTP
	totalReqs, ignoredStatic := 0, 0

	wsURLs := make(map[string]string)
	var wsList []string
	seenWS := make(map[string]bool)
	var wsFrames []target.WSFrame
	totalWSFrames := 0

	var consoleEntries []target.ConsoleEntry
	totalConsole := 0
	appendConsole := func(e target.ConsoleEntry) {
		totalConsole++
		if len(consoleEntries) < maxCapturedConsole {
			consoleEntries = append(consoleEntries, e)
			return
		}
		// Keep a sliding window of the latest entries so boot-time logs don't mask live output.
		copy(consoleEntries, consoleEntries[1:])
		consoleEntries[len(consoleEntries)-1] = e
	}

	recordWS := func(reqID string) string {
		u, ok := wsURLs[reqID]
		if !ok {
			u = "<pre-existing-ws>"
			wsURLs[reqID] = u
		}
		if !seenWS[u] {
			seenWS[u] = true
			wsList = append(wsList, u)
		}
		return u
	}

	handleEvent := func(ev CDPEvent) {
		if ev.SessionID != sid {
			return
		}
		now := time.Now().Format("15:04:05.000")
		switch ev.Method {
		case "Network.requestWillBeSent":
			if !wantNet {
				return
			}
			var p struct {
				RequestID string  `json:"requestId"`
				Type      string  `json:"type"`
				Timestamp float64 `json:"timestamp"`
				Request   struct {
					URL      string         `json:"url"`
					Method   string         `json:"method"`
					Headers  map[string]any `json:"headers"`
					PostData string         `json:"postData"`
				} `json:"request"`
			}
			if json.Unmarshal(ev.Params, &p) != nil || p.RequestID == "" {
				return
			}
			lowerURL := strings.ToLower(p.Request.URL)
			if strings.HasPrefix(lowerURL, "data:") || strings.HasPrefix(lowerURL, "blob:") {
				return
			}
			if isStaticAssetType(p.Type) {
				ignoredStatic++
				httpByID[p.RequestID] = &trackedHTTP{id: p.RequestID, ignored: true}
				return
			}
			totalReqs++
			tr := &trackedHTTP{
				id:      p.RequestID,
				startTS: p.Timestamp,
				ex: target.HTTPExchange{
					Method:          p.Request.Method,
					URL:             redactURL(p.Request.URL),
					Type:            p.Type,
					ReqHeaders:      compactHeaders(p.Request.Headers),
					PostDataPreview: truncatePreview(p.Request.PostData, maxBodyPreviewRunes),
				},
			}
			httpByID[p.RequestID] = tr
			if len(httpOrder) < maxCapturedHTTP {
				httpOrder = append(httpOrder, tr)
			}

		case "Network.responseReceived":
			if !wantNet {
				return
			}
			var p struct {
				RequestID string  `json:"requestId"`
				Type      string  `json:"type"`
				Timestamp float64 `json:"timestamp"`
				Response  struct {
					Status   int            `json:"status"`
					MimeType string         `json:"mimeType"`
					Headers  map[string]any `json:"headers"`
				} `json:"response"`
			}
			if json.Unmarshal(ev.Params, &p) != nil {
				return
			}
			tr, ok := httpByID[p.RequestID]
			if !ok || tr.ignored {
				return
			}
			tr.ex.Status = p.Response.Status
			tr.ex.MimeType = p.Response.MimeType
			if tr.ex.Type == "" {
				tr.ex.Type = p.Type
			}
			tr.ex.RespHeaders = compactHeaders(p.Response.Headers)
			if tr.startTS > 0 && p.Timestamp >= tr.startTS {
				tr.ex.DurationMs = (p.Timestamp - tr.startTS) * 1000.0
			}

		case "Network.loadingFinished":
			if !wantNet {
				return
			}
			var p struct {
				RequestID         string  `json:"requestId"`
				Timestamp         float64 `json:"timestamp"`
				EncodedDataLength float64 `json:"encodedDataLength"`
			}
			if json.Unmarshal(ev.Params, &p) != nil {
				return
			}
			tr, ok := httpByID[p.RequestID]
			if !ok || tr.ignored {
				return
			}
			tr.finished = true
			tr.ex.EncodedBytes = int64(p.EncodedDataLength)
			if tr.startTS > 0 && p.Timestamp >= tr.startTS {
				tr.ex.DurationMs = (p.Timestamp - tr.startTS) * 1000.0
			}

		case "Network.loadingFailed":
			if !wantNet {
				return
			}
			var p struct {
				RequestID string `json:"requestId"`
				ErrorText string `json:"errorText"`
				Canceled  bool   `json:"canceled"`
			}
			if json.Unmarshal(ev.Params, &p) != nil {
				return
			}
			tr, ok := httpByID[p.RequestID]
			if !ok || tr.ignored {
				return
			}
			if p.Canceled && p.ErrorText == "" {
				tr.ex.Error = "canceled"
			} else {
				tr.ex.Error = p.ErrorText
			}

		case "Network.webSocketCreated":
			if !wantNet {
				return
			}
			var p struct {
				RequestID string `json:"requestId"`
				URL       string `json:"url"`
			}
			if json.Unmarshal(ev.Params, &p) == nil && p.RequestID != "" {
				wsURLs[p.RequestID] = redactURL(p.URL)
				recordWS(p.RequestID)
			}

		case "Network.webSocketFrameSent", "Network.webSocketFrameReceived":
			if !wantNet {
				return
			}
			var p struct {
				RequestID string `json:"requestId"`
				Response  struct {
					Opcode      int    `json:"opcode"`
					PayloadData string `json:"payloadData"`
				} `json:"response"`
			}
			if json.Unmarshal(ev.Params, &p) != nil {
				return
			}
			u := recordWS(p.RequestID)
			totalWSFrames++
			if len(wsFrames) >= maxCapturedWS {
				return
			}
			dir := "recv"
			if ev.Method == "Network.webSocketFrameSent" {
				dir = "sent"
			}
			nBytes, preview := summarizeWSFrame(p.Response.Opcode, p.Response.PayloadData)
			wsFrames = append(wsFrames, target.WSFrame{
				Direction:    dir,
				URL:          u,
				Opcode:       p.Response.Opcode,
				PayloadBytes: nBytes,
				Preview:      preview,
				Time:         now,
			})

		case "Runtime.consoleAPICalled":
			if !wantConsole {
				return
			}
			var p struct {
				Type       string            `json:"type"`
				Args       []cdpRemoteObject `json:"args"`
				StackTrace *cdpStackTrace    `json:"stackTrace"`
			}
			if json.Unmarshal(ev.Params, &p) != nil {
				return
			}
			parts := make([]string, 0, len(p.Args))
			for _, a := range p.Args {
				if s := formatRemoteObject(a); s != "" {
					parts = append(parts, s)
				}
			}
			appendConsole(target.ConsoleEntry{
				Level:  p.Type,
				Text:   truncatePreview(strings.Join(parts, " "), 320),
				Source: formatCallFrame(p.StackTrace),
				Time:   now,
			})

		case "Runtime.exceptionThrown":
			if !wantConsole {
				return
			}
			var p struct {
				ExceptionDetails struct {
					Text       string           `json:"text"`
					URL        string           `json:"url"`
					LineNumber int              `json:"lineNumber"`
					Exception  *cdpRemoteObject `json:"exception"`
					StackTrace *cdpStackTrace   `json:"stackTrace"`
				} `json:"exceptionDetails"`
			}
			if json.Unmarshal(ev.Params, &p) != nil {
				return
			}
			msg := p.ExceptionDetails.Text
			if p.ExceptionDetails.Exception != nil && p.ExceptionDetails.Exception.Description != "" {
				msg = p.ExceptionDetails.Exception.Description
			}
			src := formatCallFrame(p.ExceptionDetails.StackTrace)
			if src == "" && p.ExceptionDetails.URL != "" {
				src = fmt.Sprintf("%s:%d", redactURL(p.ExceptionDetails.URL), p.ExceptionDetails.LineNumber+1)
			}
			appendConsole(target.ConsoleEntry{
				Level:  "exception",
				Text:   truncatePreview(msg, 320),
				Source: src,
				Time:   now,
			})
		}
	}

	timer := time.NewTimer(dur)
	defer timer.Stop()

loop:
	for {
		select {
		case <-timer.C:
			break loop
		case <-client.Done():
			break loop
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		case ev := <-client.Events():
			handleEvent(ev)
		}
	}

drain:
	for {
		select {
		case ev := <-client.Events():
			handleEvent(ev)
		default:
			break drain
		}
	}

	var netSum *target.NetSummary
	if wantNet {
		bodyBudget, cancelBodies := context.WithTimeout(ctx, 1500*time.Millisecond)
		fetched := 0
		requests := make([]target.HTTPExchange, len(httpOrder))
		for i, tr := range httpOrder {
			if tr.finished && tr.ex.Status > 0 && tr.ex.Error == "" && fetched < 12 &&
				isTextExchange(tr.ex.Type, tr.ex.MimeType) && bodyBudget.Err() == nil {
				callCtx, cancelCall := context.WithTimeout(bodyBudget, 300*time.Millisecond)
				var bodyResp struct {
					Body          string `json:"body"`
					Base64Encoded bool   `json:"base64Encoded"`
				}
				if client.Call(callCtx, sid, "Network.getResponseBody", map[string]any{"requestId": tr.id}, &bodyResp) == nil && bodyResp.Body != "" {
					rawBody := bodyResp.Body
					if bodyResp.Base64Encoded {
						if dec, err := base64.StdEncoding.DecodeString(rawBody); err == nil {
							rawBody = string(dec)
						}
					}
					tr.ex.BodyPreview = truncatePreview(rawBody, maxBodyPreviewRunes)
					fetched++
				}
				cancelCall()
			}
			requests[i] = tr.ex
		}
		cancelBodies()

		netSum = &target.NetSummary{
			DurationMs:    dur.Milliseconds(),
			TotalRequests: totalReqs,
			IgnoredStatic: ignoredStatic,
			Requests:      requests,
			TotalWSFrames: totalWSFrames,
			WebSockets:    wsList,
			WSFrames:      wsFrames,
		}
	}

	var conSum *target.ConsoleSummary
	if wantConsole {
		conSum = &target.ConsoleSummary{
			DurationMs:   dur.Milliseconds(),
			TotalEntries: totalConsole,
			Entries:      consoleEntries,
		}
	}
	return netSum, conSum, nil
}

type cdpRemoteObject struct {
	Type        string `json:"type"`
	Subtype     string `json:"subtype"`
	Value       any    `json:"value"`
	Description string `json:"description"`
	Preview     *struct {
		Properties []struct {
			Name  string `json:"name"`
			Value string `json:"value"`
		} `json:"properties"`
	} `json:"preview"`
}

type cdpStackTrace struct {
	CallFrames []struct {
		URL        string `json:"url"`
		LineNumber int    `json:"lineNumber"`
	} `json:"callFrames"`
}

func formatRemoteObject(o cdpRemoteObject) string {
	switch o.Type {
	case "string", "number", "boolean":
		if o.Value != nil {
			return fmt.Sprint(o.Value)
		}
	case "undefined":
		return "undefined"
	}
	if o.Description != "" {
		return o.Description
	}
	if o.Preview != nil && len(o.Preview.Properties) > 0 {
		parts := make([]string, 0, len(o.Preview.Properties))
		for _, prop := range o.Preview.Properties {
			parts = append(parts, prop.Name+": "+prop.Value)
		}
		return "{" + strings.Join(parts, ", ") + "}"
	}
	if o.Value != nil {
		if b, err := json.Marshal(o.Value); err == nil {
			return string(b)
		}
	}
	return o.Type
}

func formatCallFrame(st *cdpStackTrace) string {
	if st == nil || len(st.CallFrames) == 0 || st.CallFrames[0].URL == "" {
		return ""
	}
	cf := st.CallFrames[0]
	return fmt.Sprintf("%s:%d", redactURL(cf.URL), cf.LineNumber+1)
}

func isStaticAssetType(t string) bool {
	switch t {
	case "Image", "Font", "Stylesheet", "Media":
		return true
	}
	return false
}

func isTextExchange(reqType, mime string) bool {
	switch reqType {
	case "Fetch", "XHR", "Document":
	default:
		if !strings.Contains(strings.ToLower(mime), "json") {
			return false
		}
	}
	lower := strings.ToLower(mime)
	return lower == "" || strings.Contains(lower, "json") || strings.Contains(lower, "text") ||
		strings.Contains(lower, "javascript") || strings.Contains(lower, "xml")
}

func summarizeWSFrame(opcode int, payload string) (int, string) {
	if opcode == 1 {
		return len(payload), truncatePreview(payload, maxBodyPreviewRunes)
	}
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return len(payload), truncatePreview(payload, maxBodyPreviewRunes)
	}
	tokens := extractPrintableTokens(raw, 4, 6)
	if len(tokens) > 0 {
		return len(raw), fmt.Sprintf("[binary %dB] %s", len(raw), truncatePreview(strings.Join(tokens, ", "), maxBodyPreviewRunes-24))
	}
	n := len(raw)
	if n > 24 {
		n = 24
	}
	return len(raw), fmt.Sprintf("[binary %dB hex:%s]", len(raw), hex.EncodeToString(raw[:n]))
}

func extractPrintableTokens(data []byte, minLen, maxTokens int) []string {
	var tokens []string
	var cur []byte
	flush := func() {
		if len(cur) >= minLen && len(tokens) < maxTokens {
			tokens = append(tokens, string(cur))
		}
		cur = cur[:0]
	}
	for _, b := range data {
		if b >= 0x20 && b <= 0x7e && b != '"' && b != '\\' {
			cur = append(cur, b)
			continue
		}
		flush()
		if len(tokens) >= maxTokens {
			break
		}
	}
	flush()
	return tokens
}

func redactURL(raw string) string {
	if raw == "" || !strings.ContainsAny(raw, "?#") {
		return raw
	}
	mainPart, frag, hasFrag := strings.Cut(raw, "#")
	if base, q, hasQ := strings.Cut(mainPart, "?"); hasQ {
		mainPart = base + "?" + redactQueryPairs(q)
	}
	if hasFrag && strings.Contains(frag, "=") {
		frag = redactQueryPairs(frag)
	}
	if hasFrag {
		return mainPart + "#" + frag
	}
	return mainPart
}

func redactQueryPairs(rawQuery string) string {
	parts := strings.Split(rawQuery, "&")
	changed := false
	for i, part := range parts {
		k, _, hasEq := strings.Cut(part, "=")
		if !hasEq {
			continue
		}
		decodedKey, err := url.QueryUnescape(k)
		if err != nil {
			decodedKey = k
		}
		if isSensitiveParam(decodedKey) {
			parts[i] = k + "=<redacted>"
			changed = true
		}
	}
	if !changed {
		return rawQuery
	}
	return strings.Join(parts, "&")
}

func isSensitiveParam(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	switch lower {
	case "auth", "apikey", "key", "sig", "signature", "passwd":
		return true
	}
	return strings.Contains(lower, "token") || strings.Contains(lower, "secret") ||
		strings.Contains(lower, "api_key") || strings.Contains(lower, "password")
}

func isSensitiveHeader(lowerName string) bool {
	return strings.Contains(lowerName, "token") || strings.Contains(lowerName, "secret") ||
		strings.Contains(lowerName, "cookie") || strings.Contains(lowerName, "auth") ||
		strings.Contains(lowerName, "key")
}

func compactHeaders(raw map[string]any) map[string]string {
	if len(raw) == 0 {
		return nil
	}
	keep := map[string]bool{
		"content-type": true, "accept": true, "origin": true, "referer": true,
		"location": true, "x-requested-with": true, "x-discord-locale": true,
		"x-discord-timezone": true, "cache-control": true,
	}
	out := make(map[string]string)
	keys := make([]string, 0, len(raw))
	for k := range raw {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		lower := strings.ToLower(k)
		sens := isSensitiveHeader(lower)
		if !sens && !keep[lower] {
			continue
		}
		if len(out) >= 10 {
			break
		}
		if sens {
			out[k] = "<redacted>"
			continue
		}
		val := fmt.Sprint(raw[k])
		if lower == "referer" || lower == "location" {
			val = redactURL(val)
		}
		out[k] = truncatePreview(val, 140)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func truncatePreview(s string, max int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(s, "\r", " "), "\n", " "))
	if max <= 3 || len(s) <= max {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-3]) + "..."
}
