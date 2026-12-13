package replay

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"
)

type Request struct {
	URL    string  `json:"url"`
	Method string  `json:"method,omitempty"`
	Body   []byte  `json:"body,omitempty"`
	Frames []Frame `json:"frames,omitempty"`
}

func Record(ctx context.Context, req Request) (Exchange, error) {
	if len(req.URL) > 8192 || len(req.Method) > 16 || len(req.Body) > maxBody || len(req.Frames) > maxFrames {
		return Exchange{}, errors.New("record request exceeds limit")
	}
	u, err := url.Parse(req.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "ws") || u.User != nil || u.Hostname() != "127.0.0.1" || u.Fragment != "" {
		return Exchange{}, errors.New("record requires a literal loopback HTTP or WS URL")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return Exchange{}, errors.New("record requires an explicit port")
	}
	ex := Exchange{Method: strings.ToUpper(req.Method), Path: u.EscapedPath()}
	if ex.Path == "" {
		ex.Path = "/"
	}
	if u.RawQuery != "" {
		ex.QueryHash = digest([]byte(u.RawQuery))
	}
	if len(req.Body) > 0 {
		ex.BodyHash = digest(req.Body)
	}
	if u.Scheme == "ws" {
		if len(req.Body) != 0 || len(req.Frames) == 0 || ex.Method != "" && ex.Method != "WS" && ex.Method != "GET" {
			return Exchange{}, errors.New("expected WebSocket frame script")
		}
		ex.Method = "WS"
	} else {
		if ex.Method == "WS" || len(req.Frames) != 0 {
			return Exchange{}, errors.New("frame script requires ws://")
		}
		if ex.Method == "" {
			ex.Method = http.MethodGet
		}
	}
	if err := checkRoute(ex.Method, ex.Path); err != nil {
		return Exchange{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// A pinned address, no environment proxies and no redirects keep the
	// single explicitly selected origin authoritative for both transports.
	addr := "127.0.0.1:" + strconv.FormatUint(port, 10)
	var dialer net.Dialer
	tr := &http.Transport{DisableCompression: true, MaxResponseHeaderBytes: 64 << 10, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return dialer.DialContext(ctx, "tcp4", addr)
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Transport: tr, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	if ex.Method == "WS" {
		ex.Frames, err = recordFrames(ctx, client, req)
		if err != nil {
			return Exchange{}, requestError(err)
		}
		ex.Status = http.StatusSwitchingProtocols
	} else {
		r, err := http.NewRequestWithContext(ctx, ex.Method, req.URL, bytes.NewReader(req.Body))
		if err != nil {
			return Exchange{}, err
		}
		resp, err := client.Do(r)
		if err != nil {
			return Exchange{}, requestError(err)
		}
		defer resp.Body.Close()
		ex.Status = resp.StatusCode
		ex.ContentType = resp.Header.Get("Content-Type")
		ex.ContentEncoding = strings.ToLower(resp.Header.Get("Content-Encoding"))
		ex.Body, err = io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
		if err != nil {
			return Exchange{}, err
		}
	}
	if _, err := ex.check(); err != nil {
		return Exchange{}, err
	}
	return ex, nil
}

func requestError(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}

func recordFrames(ctx context.Context, client *http.Client, req Request) ([]Frame, error) {
	plan := Exchange{Method: "WS", Path: "/", Frames: req.Frames}
	if _, err := plan.check(); err != nil {
		return nil, err
	}
	conn, _, err := websocket.Dial(ctx, req.URL, &websocket.DialOptions{HTTPClient: client, CompressionMode: websocket.CompressionNoContextTakeover})
	if err != nil {
		return nil, err
	}
	defer conn.CloseNow()
	conn.SetReadLimit(maxBody)
	frames := make([]Frame, 0, len(req.Frames))
	total := 0
	for _, step := range req.Frames {
		if step.Send {
			if step.Hash != "" {
				return nil, errors.New("record requires explicit outgoing payloads")
			}
			if err := conn.Write(ctx, websocket.MessageType(step.Opcode), step.Data); err != nil {
				return nil, err
			}
			step.Hash = digest(step.Data)
			step.Data = nil
		} else {
			opcode, b, err := conn.Read(ctx)
			if err != nil {
				return nil, err
			}
			if int(opcode) != step.Opcode {
				return nil, errors.New("unexpected WebSocket opcode")
			}
			total += len(b)
			if total > maxTape {
				return nil, errors.New("WebSocket tape exceeds limit")
			}
			step.Data = b
		}
		frames = append(frames, step)
	}
	return frames, nil
}
