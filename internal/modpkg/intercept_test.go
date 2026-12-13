package modpkg

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/target"
)

func TestInterceptManifest(t *testing.T) {
	const base = `[mod]
id="scope"
[intercept.mock]
resource_type="Fetch"
url="https://*.example.test:*/api/*"
`
	for _, suffix := range []string{
		"body_file='../outside'", "body_file='C:/outside'", "body_file='file'\nbody='inline'",
		"replace_from=''", "replace_from='['\nregex=true", "replace_from='" + strings.Repeat("x", 1025) + "'\nregex=true",
		"replace_from='a*'\nregex=true", "stage='Request'\nreplace_from='a'", "sandbox='../../escape'",
	} {
		if _, err := ParseManifest([]byte(base + suffix)); err == nil {
			t.Errorf("accepted %q", suffix)
		}
	}
	for _, bad := range []string{"*", "https://*/*", "https://*../*", "https://a..example.test/*", "http://localhost:0/*", "http://host:65536/*", "https://example.test:/*", "file:///fixture", "https://bad@example.test/*"} {
		if _, err := ParseManifest([]byte(strings.Replace(base, "https://*.example.test:*/api/*", bad, 1) + "body='ok'")); err == nil {
			t.Error(bad)
		}
	}
	dir := t.TempDir()
	for name, body := range map[string]string{"mod.toml": base + "body_file='mock.json'", "mock.json": "{}", "mod.js": "void 0;"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mod, err := Load(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := mod.Manifest.Intercepts[0]
	pattern, _, err := r.Compile()
	if err != nil || string(r.Body) != "{}" || !pattern.MatchString("https://v1.example.test:999/api/posts") || pattern.MatchString("https://evil.test/a.example.test:999/api/posts") || pattern.MatchString("https://v1.example.test:999/else/api/posts") {
		t.Fatal("bad rule", r, err)
	}
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/mod.toml" {
			t.Errorf("requested %q", r.URL.Path)
		}
		io.WriteString(w, base+"body_file='mock.json'")
	}))
	defer srv.Close()
	if _, err := Load(context.Background(), srv.URL, srv.Client()); err == nil || !strings.Contains(err.Error(), "body_file") {
		t.Fatalf("remote body_file: %v", err)
	}
}

func TestCachedMockCannotReadLocalFile(t *testing.T) {
	root := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "XDG_CONFIG_HOME", "HOME"} {
		t.Setenv(key, root)
	}
	dir := filepath.Join(target.DataDir(), "cache", "mods", "cached-fixture")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{"mod.toml": `[mod]
id="cached-fixture"
[intercept.mock]
resource_type="Fetch"
url="https://*.example.test/*"
body_file="local.json"`, "mod.js": "void 0;", "local.json": "private"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, src := range []string{"cached-fixture", dir, filepath.Join(dir, "mod.toml")} {
		if _, err := Load(t.Context(), src, nil); err == nil || !strings.Contains(err.Error(), "body_file") {
			t.Fatal(src, err)
		}
	}
}

func FuzzInterceptManifest(f *testing.F) {
	for _, seed := range []string{`[mod]
id="m"
[intercept.rule]
url="https://*.example.test:*/item?id=*"
resource_type="Fetch"
replace_from="a+"
regex=true`, "[mod]\nid='x'\x00", `[mod]
id="\uD800"`, "[intercept.]\n", "\xff"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, src string) {
		m, err := ParseManifest([]byte(src))
		if err != nil {
			return
		}
		for _, r := range m.Intercepts {
			p, rx, err := r.Compile()
			if err != nil || p.MatchString("file:///local") || p.MatchString("https://user:password@example.test/item") || rx != nil && rx.MatchString("") {
				t.Fatalf("invalid accepted rule: %+v (%v)", r, err)
			}
		}
	})
}
