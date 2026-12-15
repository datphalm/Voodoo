//go:build windows

package modpkg

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"sync/atomic"
	"testing"

	"voodoo/internal/target"
	"voodoo/internal/testdata/junction"
)

func TestCacheJunction(t *testing.T) {
	isolateStateDir(t)
	outside := junction.New(t, filepath.Join(target.DataDir(), "cache", "mods", "linked", "src"))
	var manifest atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mod.toml":
			manifest.Store(true)
			w.Write([]byte("[mod]\nid='linked'\nentry='src/mod.js'\n"))
		case "/src/mod.js":
			w.Write([]byte("void 0"))
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	if _, err := Load(t.Context(), srv.URL, srv.Client()); err == nil || !manifest.Load() {
		t.Fatal("did not reject redirected cache after loading the manifest", err)
	}
	junction.Empty(t, outside)
}
