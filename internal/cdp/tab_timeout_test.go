package cdp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"voodoo/internal/target"
)

func TestSelectTabHonorsAttachDeadline(t *testing.T) {
	// Stall the local handshake until the caller cancels it.
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()
	res := target.AttachResult{BrowserWSURL: "ws" + strings.TrimPrefix(srv.URL, "http")}
	parent, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	opts := target.AttachOptions{URL: "https://example.invalid/", Timeout: 50 * time.Millisecond}
	err := SelectTab(parent, &res, opts, false)
	if !errors.Is(err, context.DeadlineExceeded) || parent.Err() != nil {
		t.Fatalf("selection failed to honor the requested timeout: %v, parent %v", err, parent.Err())
	}
	if len(res.Targets) != 0 {
		t.Fatal("published a target after a failed handshake")
	}
	opts.Timeout = time.Minute
	cancel()
	if err := SelectTab(parent, &res, opts, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("ignored parent cancellation: %v", err)
	}
}

func TestLaunchBrowserRequiresIsolation(t *testing.T) {
	for _, tc := range []struct {
		kind     target.Kind
		isolated bool
	}{{target.KindElectron, true}, {target.KindChromium, false}} {
		_, err := LaunchBrowser(t.Context(), target.App{Kind: tc.kind}, target.AttachOptions{Isolated: tc.isolated}, t.TempDir(), nil)
		if err == nil || !strings.Contains(err.Error(), "isolated Chromium") {
			t.Fatalf("unsafe browser launch admitted: %v", err)
		}
	}
}
