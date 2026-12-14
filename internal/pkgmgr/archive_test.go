package pkgmgr

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func archive(t testing.TB, headers ...tar.Header) []byte {
	t.Helper()
	var out bytes.Buffer
	gz := gzip.NewWriter(&out)
	tw := tar.NewWriter(gz)
	for _, h := range headers {
		check(t, tw.WriteHeader(&h))
	}
	if len(headers) == 0 || headers[len(headers)-1].Size == 0 {
		check(t, tw.Close())
	}
	check(t, gz.Close())
	return out.Bytes()
}

func TestArchiveRejections(t *testing.T) {
	testDir := t.TempDir()
	escaped := filepath.Join(testDir, "escaped")
	temp := filepath.Join(testDir, "tmp")
	check(t, os.Mkdir(temp, 0700))
	root, err := os.OpenRoot(temp)
	check(t, err)
	defer root.Close()
	reject := func(name string, b []byte, gh bool) {
		t.Helper()
		in := intake{root: root, names: make(map[string]string), left: maxPayload}
		if _, err := unpack(t.Context(), bytes.NewReader(b), gh, in.put); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	for _, name := range []string{"../escaped", "dir/../../escaped", "C:/file", "./mod.toml", "C:\\file", "/abs", "foo//bar", "a\\..\\b", "a:b", "NUL.js", "con .js", "COM1", "Lpt².ext", "file.", "bad ", "<file>", "bad\nline", "dir/AUX/x", strings.Repeat("a", 256)} {
		reject(name, archive(t, tar.Header{Name: name}), false)
	}
	if _, err := os.Stat(escaped); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("wrote outside extraction root")
	}
	for _, kind := range []byte{tar.TypeLink, tar.TypeSymlink} {
		reject("link", archive(t, tar.Header{Name: "link", Linkname: "../escaped", Typeflag: kind}), false)
	}
	reject("fifo", archive(t, tar.Header{Name: "fifo", Typeflag: tar.TypeFifo}), false)
	reject("duplicate", archive(t, tar.Header{Name: "file"}, tar.Header{Name: "file"}), false)
	reject("case alias", archive(t, tar.Header{Name: "Data/ok"}, tar.Header{Name: "data/evil"}), false)
	reject("file over directory", archive(t, tar.Header{Name: "nest/path"}, tar.Header{Name: "nest"}), false)
	reject("path over file", archive(t, tar.Header{Name: "parent"}, tar.Header{Name: "parent/child"}), false)
	reject("expanded size", archive(t, tar.Header{Name: "bomb", Size: maxPayload + 1}), false)
	reject("truncated member", archive(t, tar.Header{Name: "truncated", Size: 32}), false)
	reject("invalid prefix", archive(t, tar.Header{Name: "../bad"}), true)
	reject("different roots", archive(t, tar.Header{Name: "a/a"}, tar.Header{Name: "b/b"}), true)
	reject("unprefixed", archive(t, tar.Header{Name: "mod.toml"}), true)

	minimal := archive(t)
	reject("truncated checksum", minimal[:len(minimal)-1], false)
	reject("second gzip member", bytes.Join([][]byte{minimal, minimal}, nil), false)
	reject("trailing data", append(bytes.Clone(minimal), 'x'), false)
	minimal[len(minimal)-8] ^= 1
	reject("gzip CRC", minimal, false)
	reject("not gzip", []byte("invalid"), false)
	var corrupt bytes.Buffer
	gz := gzip.NewWriter(&corrupt)
	_, err = gz.Write(append(make([]byte, 1024), 42))
	check(t, err)
	check(t, gz.Close())
	reject("trailing uncompressed data", corrupt.Bytes(), false)
}

func TestArchiveLimits(t *testing.T) {
	var headers []tar.Header
	for i := 0; i <= maxEntries+2; i++ {
		headers = append(headers, tar.Header{Name: fmt.Sprintf("entry%d", i)})
	}
	large := archive(t, headers...)
	count := 0
	if _, err := unpack(t.Context(), bytes.NewReader(large), false, func(string, int64, io.Reader) error { count++; return nil }); err == nil || count > maxEntries+2 {
		t.Fatalf("archive count: %d, %v", count, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := unpack(ctx, bytes.NewReader(large), false, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	in := intake{names: map[string]string{}, left: 10}
	for i := 0; i < maxEntries-1; i++ {
		in.names[fmt.Sprint(i)] = ""
	}
	if err := in.put("implicit/multiple", 0, nil); err == nil {
		t.Fatal("unbounded implicit directories")
	}
	root, err := os.OpenRoot(t.TempDir())
	check(t, err)
	defer root.Close()
	in = intake{root: root, names: make(map[string]string), left: 6}
	check(t, in.put("one", 4, strings.NewReader("data")))
	if err := in.put("two", 3, strings.NewReader("big")); err == nil {
		t.Fatal("cumulative limit exceeded")
	}
	if err := in.put("short", 2, strings.NewReader("x")); err == nil {
		t.Fatal("short read")
	}
	if err := walk(t.Context(), filepath.Join(t.TempDir(), "missing"), nil); err == nil {
		t.Fatal("missing source")
	}
	if err := walk(ctx, project(t), nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPortablePaths(t *testing.T) {
	for _, name := range []string{"a.js", "com", "complex", "COM12.txt", "nested/CONSOLE", "assets/ícone.png", "folder name/a.txt", "a.b.c"} {
		if !portable(name) {
			t.Fatalf("rejected valid name %q", name)
		}
	}
	for _, name := range []string{".", "..", "", "prn.js", "CONIN$", "PRN  .ext", "foo. /bar", "../file", "dir/\x00", "./", "a\u007f", "x/../x", strings.Repeat("a/", 256) + "z"} {
		if portable(name) {
			t.Fatalf("accepted %q", name)
		}
	}
}

func FuzzPackage(f *testing.F) {
	dir := project(f)
	var good bytes.Buffer
	check(f, writeArchive(f.Context(), dir, &good))
	f.Add(good.Bytes())
	f.Add(archive(f, tar.Header{Name: "../x"}))
	f.Add(read(f, filepath.Join(dir, "voodoo.lock")))
	f.Add([]byte("gh:owner/project@feature/demo"))
	f.Add([]byte("gh:a/b@../evil"))
	f.Fuzz(func(t *testing.T, b []byte) {
		if len(b) > 1<<20 {
			return
		}
		if bytes.HasPrefix(b, []byte{0x1f, 0x8b}) {
			root, err := os.OpenRoot(t.TempDir())
			check(t, err)
			defer root.Close()
			in := intake{root: root, names: make(map[string]string), left: 2 << 20}
			if _, err := unpack(t.Context(), bytes.NewReader(b), false, in.put); err == nil {
				_, _ = audit(t.Context(), root.Name())
			}
			return
		}
		if bytes.HasPrefix(b, []byte("{")) {
			copyDir := t.TempDir()
			for _, name := range []string{"mod.toml", "mod.js"} {
				check(t, os.WriteFile(filepath.Join(copyDir, name), read(t, filepath.Join(dir, name)), 0600))
			}
			check(t, os.WriteFile(filepath.Join(copyDir, "voodoo.lock"), b, 0600))
			_, _ = audit(t.Context(), copyDir)
			return
		}
		name := string(b)
		if url, err := githubURL(name); err == nil && !strings.HasPrefix(url, "https://api.github.com/repos/") {
			t.Fatal(url)
		}
		if portable(name) && !filepath.IsLocal(filepath.FromSlash(name)) {
			t.Fatalf("unsafe local path %q", name)
		}
	})
}
