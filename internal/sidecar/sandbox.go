package sidecar

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"time"
)

func sandboxTime(w http.ResponseWriter, r *http.Request) {
	var offset int64
	if raw := r.URL.Query().Get("offset"); raw != "" {
		seconds, err := strconv.ParseInt(raw, 10, 32)
		if err != nil || seconds < -31536000 || seconds > 31536000 {
			writeError(w, http.StatusBadRequest, "invalid offset")
			return
		}
		offset = seconds
	}
	now := time.Now().UTC().Add(time.Duration(offset) * time.Second)
	writeJSON(w, http.StatusOK, map[string]any{"utc": now, "unix": now.Unix(), "offset": offset})
}

func SandboxTime(ctx context.Context, sc *Info, offset string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sc.URL+"/api/sandbox/time?offset="+url.QueryEscape(offset), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Voodoo-Token", sc.Token)
	resp, err := probeHTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, errors.New("sandbox time unavailable")
	}
	return io.ReadAll(io.LimitReader(resp.Body, 1024))
}
