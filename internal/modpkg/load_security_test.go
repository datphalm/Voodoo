package modpkg

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"voodoo/internal/target"
)

func TestRemoteModCredentialAndRedirectBoundaries(t *testing.T) {
	isolateStateDir(t)
	var escaped atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good/mod.toml", "/redirect/mod.toml":
			w.Write([]byte("[mod]\nid='secure'\nentry='src/mod.js'\n"))
		case "/good/src/mod.js":
			w.Write([]byte("void 0"))
		case "/redirect/src/mod.js":
			http.Redirect(w, r, "/outside.js?ticket=private", http.StatusFound)
		case "/outside.js":
			escaped.Store(true)
		}
	}))
	defer srv.Close()
	for _, u := range []string{
		strings.Replace(srv.URL, "://", "://user:private@", 1) + "/good",
		srv.URL + "/redirect?token=private",
	} {
		if _, err := Load(t.Context(), u, srv.Client()); err == nil || strings.Contains(err.Error(), "private") {
			t.Error("accepted unsafe source or exposed URL credentials")
		}
	}
	if escaped.Load() {
		t.Error("requested escaped entry")
	}
	for range 2 {
		got, err := Load(t.Context(), srv.URL+"/good?token=private", srv.Client())
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(got.Source, "private") {
			t.Fatal("cached a credential")
		}
		if b, err := os.ReadFile(got.EntryPath); err != nil || string(b) != "void 0" {
			t.Error("entry not saved")
		}
	}
}

func TestCacheSubdirectoryLink(t *testing.T) {
	isolateStateDir(t)
	dir := filepath.Join(target.DataDir(), "cache", "mods", "linked")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := os.Symlink(out, filepath.Join(dir, "src")); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/mod.toml" {
			w.Write([]byte("[mod]\nid='linked'\nentry='src/mod.js'\n"))
		} else {
			w.Write([]byte("void 0"))
		}
	}))
	defer srv.Close()
	if _, err := Load(t.Context(), srv.URL, srv.Client()); err == nil {
		t.Fatal("followed cache link")
	}
	if files, err := os.ReadDir(out); err != nil || len(files) != 0 {
		t.Fatal("wrote outside cache")
	}
}
