package pkgmgr

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"
)

func githubURL(source string) (string, error) {
	slug, ref, hasRef := strings.Cut(strings.TrimPrefix(source, "gh:"), "@")
	owner, repo, _ := strings.Cut(slug, "/")
	if !strings.HasPrefix(source, "gh:") || len(owner) > 39 || len(repo) > 100 || len(ref) > 255 ||
		owner == "" || repo == "" || strings.ContainsAny(owner, "_.") || strings.Contains(repo, "/") ||
		strings.HasPrefix(owner, "-") || strings.HasSuffix(owner, "-") || hasRef && ref == "" {
		return "", errors.New("expected gh:owner/repo[@ref]")
	}
	for _, s := range []string{owner, repo, ref} {
		if strings.Contains(s, "..") || strings.Contains(s, "//") || strings.HasPrefix(s, "/") || strings.HasSuffix(s, "/") {
			return "", errors.New("invalid GitHub path")
		}
		for part := range strings.SplitSeq(s, "/") {
			if part == "." {
				return "", errors.New("invalid GitHub path")
			}
		}
		for _, c := range s {
			if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.ContainsRune("_-./", c)) {
				return "", errors.New("invalid GitHub reference")
			}
		}
	}
	endpoint := "https://api.github.com/repos/" + slug + "/tarball"
	if hasRef {
		endpoint += "/" + url.PathEscape(ref)
	}
	return endpoint, nil
}

var restricted = [...]netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"), netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/32"), netip.MustParsePrefix("2001:db8::/32"), netip.MustParsePrefix("2002::/16"),
}

var publicIPv6 = netip.MustParsePrefix("2000::/3")

// Check each resolved address at connect time, including retries after DNS changes.
func publicSocket(_, address string, _ syscall.RawConn) error {
	endpoint, err := netip.ParseAddrPort(address)
	if err != nil {
		return err
	}
	ip := endpoint.Addr().Unmap()
	if endpoint.Port() != 443 || !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.Zone() != "" || ip.Is6() && !publicIPv6.Contains(ip) {
		return errors.New("refusing non-public package endpoint")
	}
	for _, block := range restricted {
		if block.Contains(ip) {
			return errors.New("refusing reserved package endpoint")
		}
	}
	return nil
}

func fetch(ctx context.Context, source string, transport http.RoundTripper) (io.ReadCloser, error) {
	endpoint, err := githubURL(source)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "voodoo")
	req.Header.Set("Accept", "application/vnd.github+json")
	if transport == nil {
		d := net.Dialer{Timeout: 10 * time.Second, Control: publicSocket}
		transport = &http.Transport{DialContext: d.DialContext, TLSHandshakeTimeout: 10 * time.Second,
			MaxResponseHeaderBytes: 64 << 10, DisableCompression: true, DisableKeepAlives: true}
	}
	client := http.Client{Transport: transport, Timeout: 60 * time.Second, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		u := r.URL
		if len(via) > 3 || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
			(u.Host != "codeload.github.com" && u.Host != "api.github.com") {
			return errors.New("refusing package redirect outside GitHub")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxCompressed {
		resp.Body.Close()
		return nil, fmt.Errorf("GitHub tarball rejected (HTTP %d, %d bytes)", resp.StatusCode, resp.ContentLength)
	}
	return resp.Body, nil
}
