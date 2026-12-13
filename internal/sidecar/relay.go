package sidecar

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"voodoo/internal/target"
)

const (
	maxRelayReqBytes  = 4 << 20
	maxRelayRespBytes = 8 << 20
)

var hopByHopHeaders = map[string]bool{
	"connection": true, "proxy-connection": true, "keep-alive": true,
	"proxy-authenticate": true, "proxy-authorization": true, "te": true,
	"trailer": true, "transfer-encoding": true, "upgrade": true, "host": true,
}

func newRelayClient(sidecarPort int) *http.Client {
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	tr := &http.Transport{
		Proxy: nil,
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, portStr, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, fmt.Errorf("blocked relay address: %w", err)
			}
			port, err := strconv.Atoi(portStr)
			if err != nil || port < 1 || port > 65535 {
				return nil, fmt.Errorf("blocked relay port %q", portStr)
			}
			ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(ips) == 0 {
				if err == nil {
					err = errors.New("no addresses resolved")
				}
				return nil, fmt.Errorf("relay DNS lookup failed for %q: %w", host, err)
			}

			var blockedPorts map[int]bool
			for _, ipAddr := range ips {
				if err := validateRelayIPPort(ipAddr.IP, port, sidecarPort, func() map[int]bool {
					if blockedPorts == nil {
						blockedPorts = activeLoopbackBlockPorts()
					}
					return blockedPorts
				}); err != nil {
					return nil, err
				}
			}

			var lastErr error
			for _, ipAddr := range ips {
				if conn, dErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), portStr)); dErr == nil {
					return conn, nil
				} else {
					lastErr = dErr
				}
			}
			return nil, lastErr
		},
	}

	return &http.Client{
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("relay exceeded max redirects (5)")
			}
			if !strings.EqualFold(req.URL.Scheme, "http") && !strings.EqualFold(req.URL.Scheme, "https") {
				return fmt.Errorf("blocked redirect scheme %q", req.URL.Scheme)
			}
			return nil
		},
	}
}

func validateRelayIPPort(ip net.IP, port, sidecarPort int, loadBlocked func() map[int]bool) error {
	if ip == nil {
		return errors.New("blocked relay target: nil ip")
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() {
		return fmt.Errorf("blocked relay target ip %s", ip)
	}
	if !ip.IsLoopback() && !ip.IsUnspecified() {
		return nil
	}
	if port == sidecarPort {
		return fmt.Errorf("blocked loopback relay to sidecar port %d", port)
	}
	if port >= 9222 && port <= 9299 {
		return fmt.Errorf("blocked loopback relay to CDP port %d", port)
	}
	if loadBlocked != nil && loadBlocked()[port] {
		return fmt.Errorf("blocked loopback relay to active voodoo port %d", port)
	}
	return nil
}

func activeLoopbackBlockPorts() map[int]bool {
	sessions := target.LoadSessions()
	out := make(map[int]bool, len(sessions)*2)
	for _, s := range sessions {
		if s.Port > 0 {
			out[s.Port] = true
		}
		if _, portStr, err := net.SplitHostPort(s.KeeperAddr); err == nil {
			if p, err := strconv.Atoi(portStr); err == nil && p > 0 {
				out[p] = true
			}
		}
	}
	return out
}

func (s *Server) handleRelay(w http.ResponseWriter, r *http.Request) {
	var req struct {
		URL        string            `json:"url"`
		Method     string            `json:"method"`
		Headers    map[string]string `json:"headers"`
		Body       string            `json:"body"`
		BodyBase64 string            `json:"bodyBase64"`
		TimeoutMs  int               `json:"timeoutMs"`
	}
	if !readJSONBody(w, r, maxRelayReqBytes, &req) {
		return
	}

	parsed, err := url.Parse(strings.TrimSpace(req.URL))
	if err != nil || parsed.Scheme == "" {
		writeError(w, http.StatusBadRequest, "valid relay url is required")
		return
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		writeError(w, http.StatusForbidden, "relay only supports http and https")
		return
	}
	if parsed.Host == "" {
		writeError(w, http.StatusBadRequest, "valid relay url host is required")
		return
	}

	method := strings.ToUpper(strings.TrimSpace(req.Method))
	if method == "" {
		method = http.MethodGet
	}

	var bodyReader io.Reader
	if req.BodyBase64 != "" {
		raw, err := base64.StdEncoding.DecodeString(req.BodyBase64)
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid bodyBase64: "+err.Error())
			return
		}
		bodyReader = bytes.NewReader(raw)
	} else if req.Body != "" {
		bodyReader = strings.NewReader(req.Body)
	}

	timeout := 15 * time.Second
	if req.TimeoutMs > 0 {
		timeout = time.Duration(min(max(req.TimeoutMs, 100), 30000)) * time.Millisecond
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()

	outReq, err := http.NewRequestWithContext(ctx, method, parsed.String(), bodyReader)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	for k, v := range req.Headers {
		if !hopByHopHeaders[strings.ToLower(strings.TrimSpace(k))] {
			outReq.Header.Set(k, v)
		}
	}

	resp, err := s.relayClient.Do(outReq)
	if err != nil {
		status := http.StatusBadGateway
		if strings.Contains(err.Error(), "blocked ") {
			status = http.StatusForbidden
		}
		writeError(w, status, err.Error())
		return
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, maxRelayRespBytes+1))
	if err != nil {
		writeError(w, http.StatusBadGateway, err.Error())
		return
	}
	if len(respBytes) > maxRelayRespBytes {
		writeError(w, http.StatusBadGateway, "relay response exceeded 8 MiB cap")
		return
	}

	headers := make(map[string]string, len(resp.Header))
	for k, vals := range resp.Header {
		if !hopByHopHeaders[strings.ToLower(k)] && len(vals) > 0 {
			headers[k] = strings.Join(vals, ", ")
		}
	}

	out := struct {
		Status     int               `json:"status"`
		StatusText string            `json:"statusText"`
		Headers    map[string]string `json:"headers,omitempty"`
		Body       string            `json:"body,omitempty"`
		BodyBase64 string            `json:"bodyBase64,omitempty"`
	}{Status: resp.StatusCode, StatusText: resp.Status, Headers: headers}
	if utf8.Valid(respBytes) {
		out.Body = string(respBytes)
	} else {
		out.BodyBase64 = base64.StdEncoding.EncodeToString(respBytes)
	}
	writeJSON(w, http.StatusOK, out)
}
