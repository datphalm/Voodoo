package pkgmgr

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/runtime"
)

func TestGitHubPull(t *testing.T) {
	ctx := t.Context()
	dir := project(t)
	var b bytes.Buffer
	gz := gzip.NewWriter(&b)
	tw := tar.NewWriter(gz)
	check(t, tw.WriteHeader(&tar.Header{Name: "pax_global_header", Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": "ABC"}}))
	const prefix = "owner-project-123/"
	check(t, tw.WriteHeader(&tar.Header{Name: prefix, Typeflag: tar.TypeDir}))
	for _, name := range []string{"mod.toml", "mod.js", "voodoo.lock"} {
		data := read(t, filepath.Join(dir, name))
		check(t, tw.WriteHeader(&tar.Header{Name: prefix + name, Size: int64(len(data))}))
		_, err := tw.Write(data)
		check(t, err)
	}
	check(t, tw.Close())
	check(t, gz.Close())

	const redir = "https://codeload.github.com/owner/project/legacy.tar.gz/main"
	ts := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Host == "codeload.github.com" && r.URL.Path == "/owner/project/legacy.tar.gz/main" {
			_, _ = w.Write(b.Bytes())
			return
		}
		if r.Host != "api.github.com" || !strings.HasPrefix(r.URL.Path, "/repos/owner/project/tarball") || r.Header.Get("User-Agent") != "voodoo" {
			t.Errorf("unexpected %s %s", r.Host, r.URL)
			http.Error(w, "unexpected request", 400)
			return
		}
		switch filepath.Base(r.URL.Path) {
		case "main", "tarball":
			http.Redirect(w, r, redir, 302)
		case "private":
			http.Redirect(w, r, "https://10.1.2.3/mod", 302)
		case "port":
			http.Redirect(w, r, "https://codeload.github.com:80/mod", 302)
		case "spoof":
			http.Redirect(w, r, "https://api.github.com.evil.invalid/mod", 302)
		case "user":
			http.Redirect(w, r, "https://name@api.github.com/repo", 302)
		case "downgrade":
			http.Redirect(w, r, "http://api.github.com/x", 302)
		case "loop":
			http.Redirect(w, r, r.URL.Path, 302)
		case "large":
			w.Header().Set("Content-Length", fmt.Sprint(maxCompressed+1))
		case "broken":
			_, _ = w.Write([]byte("broken gzip"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	tr := ts.Client().Transport.(*http.Transport).Clone()
	defer tr.CloseIdleConnections()
	tr.TLSClientConfig.ServerName = "example.com"
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != "api.github.com:443" && address != "codeload.github.com:443" {
			t.Errorf("redirect reached dialer: %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, ts.Listener.Addr().String())
	}

	for _, suffix := range []string{"", "@main"} {
		dest := filepath.Join(t.TempDir(), "installed")
		ref := PackageRef{Source: "gh:owner/project" + suffix, SHA256: fmt.Sprintf("%x", sha256.Sum256(b.Bytes()))}
		got, err := pull(ctx, ref, PullOptions{Dest: dest}, tr)
		check(t, err)
		check(t, runtime.VerifyLock(dest))
		if got.ID != "demo" || got.SHA256 != ref.SHA256 || !bytes.Equal(read(t, filepath.Join(dest, "mod.js")), read(t, filepath.Join(dir, "mod.js"))) {
			t.Fatal(got)
		}
	}
	for _, suffix := range []string{"private", "port", "spoof", "user", "downgrade", "loop", "large", "broken", "missing"} {
		dest := filepath.Join(t.TempDir(), "bad")
		if _, err := pull(ctx, PackageRef{Source: "gh:owner/project@" + suffix}, PullOptions{Dest: dest}, tr); err == nil {
			t.Fatalf("accepted @%s", suffix)
		}
		if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created destination for @%s", suffix)
		}
	}
}

func TestSourcePolicy(t *testing.T) {
	for _, src := range []string{"repo", "gh:", "gh:u/", "gh:-u/repo", "gh:u/r.e/p", "gh:u/r@", "gh:u/r@../ref", "gh:user/repo@a//b", "gh:u/r@/x", "gh:u/r@v#tag", "gh:u/r@x?secret", "gh:a.b/r@v", "gh:u/r@owner@example.com", "gh:evil/r@https://127.0.0.1"} {
		if _, err := githubURL(src); err == nil {
			t.Fatal(src)
		}
	}
	if u, err := githubURL("gh:owner/project@feature/release"); err != nil || u != "https://api.github.com/repos/owner/project/tarball/feature%2Frelease" {
		t.Fatal(u, err)
	}
	for _, addr := range []string{
		"not-an-ip:443", "10.1.1.1:443", "127.0.0.1:443", "[::1]:443", "[::ffff:192.168.0.1]:443",
		"[fc00::1]:443", "[fe80::b]:443", "[64:ff9b::a00:1]:443", "100.66.7.8:443", "198.19.1.2:443",
		"192.0.2.10:443", "169.254.169.254:443", "255.255.255.255:443", "1.1.1.1:80", "[2001:db8::4]:443",
	} {
		if publicSocket("", addr, nil) == nil {
			t.Fatal("allowed address", addr)
		}
	}
	for _, addr := range []string{"140.82.114.6:443", "[2606:4700:4700::1111]:443"} {
		check(t, publicSocket("", addr, nil))
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := fetch(ctx, "gh:u/r", nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := fetch(ctx, "gh:", nil); err == nil {
		t.Fatal("invalid slug")
	}
}
