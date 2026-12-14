package sandbox

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
)

var ErrDenied = errors.New("capability denied")

type Gate struct {
	allowed map[string]struct{}
}

func ParseCapability(raw string) (string, error) {
	if len(raw) > 260 {
		return "", errors.New("capability too long")
	}
	for _, r := range raw {
		if r > 127 || r < 33 {
			return "", errors.New("capability must be a nonempty ASCII token")
		}
	}
	c := strings.ToLower(raw)
	switch c {
	case "dom", "graph", "bus", "room", "layer", "vdp", "state", "relay", "sidecar", "uia", "ghost", "shader":
		return c, nil
	}
	host, ok := strings.CutPrefix(c, "net:")
	if !ok || host == "" || len(host) > 253 {
		return "", errors.New("invalid capability")
	}
	if addr, err := netip.ParseAddr(host); err == nil && addr.Zone() == "" {
		return "net:" + addr.String(), nil
	}
	for label := range strings.SplitSeq(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return "", errors.New("invalid net host")
		}
		for _, r := range label {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return "", errors.New("invalid net host")
			}
		}
	}
	return c, nil
}

func NewGate(schema int, capabilities []string) (Gate, error) {
	if schema != 0 && schema != 3 || len(capabilities) > 256 {
		return Gate{}, errors.New("invalid schema or capability count")
	}
	g := Gate{allowed: make(map[string]struct{}, len(capabilities))}
	if schema == 0 {
		g.allowed["dom"] = struct{}{}
	}
	for _, raw := range capabilities {
		if schema == 0 {
			switch raw {
			case "net", "state", "room", "bus", "relay", "sidecar":
				g.allowed[raw] = struct{}{}
				continue
			default:
				return Gate{}, fmt.Errorf("%w: legacy manifest cannot grant v0.3 operations", ErrDenied)
			}
		}
		c, err := ParseCapability(raw)
		if err != nil {
			return Gate{}, fmt.Errorf("%w: %v", ErrDenied, err)
		}
		g.allowed[c] = struct{}{}
	}
	return g, nil
}

func (g Gate) Require(capability string) error {
	if _, ok := g.allowed[capability]; ok {
		return nil
	}
	if len(capability) > 260 {
		return ErrDenied
	}
	return fmt.Errorf("%w: %s", ErrDenied, capability)
}

func URLCapability(rawURL string) (string, error) {
	if len(rawURL) > 8192 || strings.ContainsAny(rawURL, "\\\r\n\t") {
		return "", ErrDenied
	}
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || u.Opaque != "" || u.Hostname() == "" || strings.HasSuffix(u.Host, ":") {
		return "", ErrDenied
	}
	switch u.Scheme {
	case "http", "https", "ws", "wss":
	default:
		return "", ErrDenied
	}
	if strings.HasPrefix(u.Host, "[") {
		addr, err := netip.ParseAddr(u.Hostname())
		if err != nil || !addr.Is6() {
			return "", ErrDenied
		}
	} else if strings.Contains(u.Hostname(), ":") {
		return "", ErrDenied
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
			return "", ErrDenied
		}
	}
	c, err := ParseCapability("net:" + u.Hostname())
	if err != nil {
		return "", ErrDenied
	}
	return c, nil
}

func (g Gate) CheckURL(rawURL string) error {
	c, err := URLCapability(rawURL)
	if err != nil {
		return err
	}
	if _, ok := g.allowed["net"]; ok {
		return nil
	}
	return g.Require(c)
}
