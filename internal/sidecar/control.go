package sidecar

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// The control token is local to the CLI and is never included in a page bundle.
type Control struct {
	Run   func(context.Context, string, json.RawMessage) (any, error)
	Event func(topic, app string, data json.RawMessage)
	Close func() error
}

func (s *Server) Publish(topic, app string, data json.RawMessage) int {
	return s.bus.publish(topic, app, "host", data)
}

func (s *Server) authorizedControl(r *http.Request) bool {
	if s.info.ControlToken == "" || r.Method != http.MethodPost || r.Host != s.info.Addr || r.URL.IsAbs() || r.URL.RawQuery != "" || r.URL.ForceQuery || len(r.Header.Values("X-Voodoo-Token")) != 0 || len(r.Header.Values("Authorization")) != 1 {
		return false
	}
	for _, name := range []string{"Origin", "Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest", "Sec-Fetch-User"} {
		if len(r.Header.Values(name)) != 0 {
			return false
		}
	}
	return subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.info.ControlToken)) == 1
}

func (s *Server) controlRequest(w http.ResponseWriter, r *http.Request) {
	if s.control.Run == nil || !s.authorizedControl(r) {
		writeError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	var in struct {
		Op   string
		Args json.RawMessage
	}
	if !readJSONBody(w, r, 32<<20, &in) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	result, err := s.control.Run(ctx, in.Op, in.Args)
	if err != nil {
		msg := strings.ReplaceAll(err.Error(), s.info.ControlToken, "[redacted]")
		writeError(w, http.StatusBadRequest, strings.ReplaceAll(msg, s.info.Token, "[redacted]"))
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, result)
}

var controlHTTP = &http.Client{Timeout: 50 * time.Second, CheckRedirect: probeHTTP.CheckRedirect}

func Call(ctx context.Context, info *Info, op string, args any) (json.RawMessage, error) {
	if info == nil || info.ControlToken == "" {
		return nil, errors.New("no v0.3 Sidecar session")
	}
	b, err := json.Marshal(struct {
		Op   string
		Args any
	}{op, args})
	if err != nil {
		return nil, err
	}
	if len(b) > 32<<20 {
		return nil, errors.New("control request exceeds 32 MiB")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, info.URL+"/api/control", bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+info.ControlToken)
	res, err := controlHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	body, err := io.ReadAll(io.LimitReader(res.Body, (32<<20)+1))
	if err != nil {
		return nil, err
	}
	if len(body) > 32<<20 {
		return nil, errors.New("control response exceeds 32 MiB")
	}
	if res.StatusCode != http.StatusOK {
		var failure struct{ Error string }
		if json.Unmarshal(body, &failure) == nil && failure.Error != "" {
			return nil, errors.New(failure.Error)
		}
		return nil, fmt.Errorf("sidecar control: HTTP %d", res.StatusCode)
	}
	if !json.Valid(body) {
		return nil, errors.New("malformed control response")
	}
	return json.RawMessage(body), nil
}
