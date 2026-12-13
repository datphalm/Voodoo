package cdp

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"voodoo/internal/target"
)

func ValidateURL(raw string) error {
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return errors.New("--url requires an absolute HTTP(S) URL without credentials")
	}
	return nil
}

func tabMatches(t target.CDPTarget, filter string) bool {
	f := strings.ToLower(filter)
	return strings.Contains(strings.ToLower(t.ID), f) || strings.Contains(strings.ToLower(t.Title), f) || strings.Contains(strings.ToLower(t.URL), f)
}

// An injection must attach and enable Fetch before the first document request.
func SelectTab(ctx context.Context, res *target.AttachResult, opts target.AttachOptions, deferNavigation bool) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var pages []target.CDPTarget
	for _, t := range res.Targets {
		if t.Type != "page" && t.Type != "webview" {
			continue
		}
		if opts.Tab == "" && opts.URL != "" && (t.URL != "about:blank" || res.Reused) {
			continue
		}
		if !isEligiblePageTarget(t) && t.URL != "about:blank" {
			continue
		}
		if tabMatches(t, opts.Tab) {
			pages = append(pages, t)
		}
	}
	if len(pages) > 1 || (len(pages) == 0 && (opts.Tab != "" || opts.URL == "")) {
		return fmt.Errorf("matched %d tabs for %q; select one with --tab ID", len(pages), opts.Tab)
	}
	if len(pages) == 1 && (deferNavigation || opts.URL == "") {
		res.Targets = pages
		return nil
	}
	c, err := DialCDP(ctx, res.BrowserWSURL)
	if err != nil {
		return err
	}
	defer c.Close()
	if len(pages) == 0 {
		raw := opts.URL
		if deferNavigation {
			raw = "about:blank"
		}
		var created struct{ TargetID string }
		if err := c.Call(ctx, "", "Target.createTarget", map[string]string{"url": raw}, &created); err != nil {
			return err
		}
		pages = []target.CDPTarget{{Type: "page", URL: raw, ID: created.TargetID}}
	} else {
		sid, err := c.attach(ctx, pages[0].ID)
		if err != nil {
			return err
		}
		if err := navigate(ctx, c, sid, opts.URL); err != nil {
			return err
		}
		pages[0].URL = opts.URL
	}
	res.Targets = pages
	return nil
}

func navigate(ctx context.Context, c *CDPClient, sid, raw string) error {
	var out struct{ ErrorText string }
	if err := c.Call(ctx, sid, "Page.navigate", map[string]string{"url": raw}, &out); err != nil {
		return err
	}
	if out.ErrorText != "" {
		return fmt.Errorf("navigation failed: %s", out.ErrorText)
	}
	return nil
}
