package trace

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"voodoo/internal/cdp"
)

//go:embed probe.js
var probe string

const bindingPrefix = "__voodooTrace"

type capture struct {
	client           *cdp.CDPClient
	sid, key, script string
	stopped          chan struct{}
}

func (r *Recorder) Binding() string { return r.binding }

// A recovery receipt stores only a generated binding name, never executable JS.
func Uninstall(key string) (string, error) {
	suffix, ok := strings.CutPrefix(key, bindingPrefix)
	if !ok || len(suffix) < 26 || len(suffix) > 64 || strings.Trim(suffix, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		return "", errors.New("invalid trace binding")
	}
	return "(()=>{const k='" + key + "';window[Symbol.for(k)]?.();delete window[k]})()", nil
}

func (p *capture) eval(ctx context.Context, script string) error {
	var result struct{ ExceptionDetails json.RawMessage }
	if err := p.client.Call(ctx, p.sid, "Runtime.evaluate", map[string]string{"expression": script}, &result); err != nil {
		return err
	}
	if len(result.ExceptionDetails) != 0 {
		return errors.New("could not run trace observer")
	}
	return nil
}

// A separate flattened session leaves the graph event reader and the
// application's Fetch interception policy intact. Network is passive.
func (r *Recorder) Attach(ctx context.Context, browserWSURL, pageID string) (err error) {
	r.pageMu.Lock()
	defer r.pageMu.Unlock()
	select {
	case <-r.done:
		return errors.New("trace is closed")
	default:
	}
	if r.page != nil || pageID == "" {
		return errors.New("trace requires one unbound page")
	}
	client, err := cdp.DialCDP(ctx, browserWSURL)
	if err != nil {
		return err
	}
	p := &capture{client: client, key: r.binding, stopped: make(chan struct{})}
	defer func() {
		if err != nil {
			err = errors.Join(err, p.close())
		}
	}()
	var attached struct{ SessionID string }
	if err = client.Call(ctx, "", "Target.attachToTarget", map[string]any{"targetId": pageID, "flatten": true}, &attached); err != nil {
		return err
	}
	p.sid = attached.SessionID
	if p.sid == "" {
		return errors.New("CDP returned no page session")
	}
	for _, method := range []string{"Runtime.enable", "Page.enable", "Network.enable"} {
		if err = client.Call(ctx, p.sid, method, nil, nil); err != nil {
			return err
		}
	}
	if err = client.Call(ctx, p.sid, "Runtime.addBinding", map[string]string{"name": p.key}, nil); err != nil {
		return err
	}
	expr := "(" + probe + ")('" + p.key + "')"
	var init struct{ Identifier string }
	if err = client.Call(ctx, p.sid, "Page.addScriptToEvaluateOnNewDocument", map[string]any{"source": expr, "runImmediately": true}, &init); err != nil {
		return err
	}
	p.script = init.Identifier
	if p.script == "" {
		return errors.New("CDP returned no observer script ID")
	}
	if err = p.eval(ctx, expr); err != nil {
		return err
	}
	r.page = p
	go p.read(r)
	return nil
}

func (p *capture) read(r *Recorder) {
	defer close(p.stopped)
	timer := time.NewTicker(10 * time.Second)
	defer timer.Stop()
	for {
		select {
		case <-r.done:
			return
		case <-p.client.Done():
			return
		case <-timer.C:
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			_ = p.eval(ctx, "window[Symbol.for('"+p.key+"')]?.(true)")
			cancel()
		case msg := <-p.client.Events():
			if msg.SessionID != p.sid {
				continue
			}
			if e := p.event(msg); e.Topic != "" {
				r.Record(e)
			}
		}
	}
}

func (p *capture) event(msg cdp.CDPEvent) TraceEvent {
	var e TraceEvent
	switch msg.Method {
	case "Runtime.bindingCalled":
		var b struct{ Name, Payload string }
		var hit struct{ Topic, Selector string }
		if len(msg.Params) > 2048 || json.Unmarshal(msg.Params, &b) != nil || b.Name != p.key || json.Unmarshal([]byte(b.Payload), &hit) != nil || !label(hit.Selector, 160) {
			break
		}
		switch hit.Topic {
		case "input.click", "input.change", "input.submit", "dom.changed":
			e = TraceEvent{Source: "cdp", Topic: hit.Topic, Selector: hit.Selector, Fingerprint: digest(hit.Selector)}
		}
	case "Network.requestWillBeSent", "Network.responseReceived":
		var req struct {
			Type     string
			Response struct{ Status int }
		}
		if json.Unmarshal(msg.Params, &req) != nil || req.Type != "Fetch" && req.Type != "XHR" {
			break
		}
		e.Source, e.Topic = "wire", "wire.fetch.request"
		if msg.Method == "Network.responseReceived" {
			e.Topic = "wire.fetch.response"
			e.Data, _ = json.Marshal(req.Response.Status)
		}
	case "Network.webSocketFrameSent", "Network.webSocketFrameReceived":
		e.Source, e.Topic = "wire", "wire.ws.sent"
		if msg.Method == "Network.webSocketFrameReceived" {
			e.Topic = "wire.ws.received"
		}
		var ws struct {
			Response struct {
				Opcode      int
				PayloadData string
			}
		}
		if len(msg.Params) > 1<<20 || json.Unmarshal(msg.Params, &ws) != nil {
			break
		}
		data := ws.Response.PayloadData
		n := len(data)
		if ws.Response.Opcode != 1 {
			n = max(0, n/4*3-(n-len(strings.TrimRight(data, "="))))
		}
		e.Data, _ = json.Marshal(map[string]int{"opcode": ws.Response.Opcode, "bytes": n})
	}
	return e
}

func (p *capture) close() error {
	select {
	case <-p.client.Done():
		return p.client.Close()
	default:
	}
	var err error
	if p.sid != "" {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if p.script != "" {
			err = p.client.Call(ctx, p.sid, "Page.removeScriptToEvaluateOnNewDocument", map[string]string{"identifier": p.script}, nil)
		}
		expr, _ := Uninstall(p.key)
		err = errors.Join(err, p.eval(ctx, expr), p.client.Call(ctx, p.sid, "Runtime.removeBinding", map[string]string{"name": p.key}, nil))
	}
	return errors.Join(err, p.client.Close())
}

func (r *Recorder) Close() error {
	r.pageMu.Lock()
	defer r.pageMu.Unlock()
	r.mu.Lock()
	select {
	case <-r.done:
		r.mu.Unlock()
		return nil
	default:
		close(r.done)
	}
	r.mu.Unlock()
	if p := r.page; p != nil {
		<-p.stopped
		r.page = nil
		return p.close()
	}
	return nil
}
