package pkgmgr

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"voodoo/internal/runtime"
	"voodoo/internal/sandbox"
)

func check(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(name)
	check(t, err)
	return b
}

func project(t testing.TB) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "demo")
	got, err := Init(t.Context(), dir, "")
	check(t, err)
	if got.ID != "demo" || got.Version != "0.1.0" || !slices.Equal(got.Targets, []string{"*"}) || got.Capabilities.Entry != "mod.js" ||
		!slices.Equal(got.Capabilities.Requested, []string{"dom"}) || len(got.SHA256) != 64 {
		t.Fatalf("unexpected starter: %+v", got)
	}
	return dir
}

func TestLifecycle(t *testing.T) {
	ctx := t.Context()
	dir := project(t)
	path := filepath.Join(dir, "assets", "nested")
	check(t, os.MkdirAll(path, 0700))
	name := filepath.Join(path, strings.Repeat("界", 40)+".txt")
	check(t, os.WriteFile(name, []byte("local asset"), 0600))
	check(t, os.Mkdir(filepath.Join(dir, "empty"), 0700))
	check(t, runtime.WriteLock(dir))
	v, err := Verify(ctx, PackageRef{Source: dir})
	check(t, err)
	first, err := Pack(ctx, dir, "")
	check(t, err)
	stamp := time.Unix(1234567890, 0)
	check(t, os.Chtimes(name, stamp, stamp))
	second, err := Pack(ctx, dir, filepath.Join(t.TempDir(), "second.tar.gz"))
	check(t, err)
	b := read(t, first.Path)
	if !bytes.Equal(b, read(t, second.Path)) || first.Bytes != int64(len(b)) || first.SHA256 != fmt.Sprintf("%x", sha256.Sum256(b)) {
		t.Fatal("archive changed with source metadata or reported an incorrect digest")
	}
	gz, err := gzip.NewReader(bytes.NewReader(b))
	check(t, err)
	defer gz.Close()
	tr := tar.NewReader(gz)
	var paths []string
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		check(t, err)
		if h.Uid != 0 || h.Gid != 0 || h.ModTime.Unix() != 0 || h.Mode != 0600 && h.Mode != 0700 {
			t.Fatalf("noncanonical header %+v", h)
		}
		paths = append(paths, h.Name)
	}
	if !slices.IsSorted(paths) || len(paths) != 7 {
		t.Fatal(paths)
	}
	for _, ref := range []PackageRef{{Source: dir, SHA256: v.SHA256}, {Source: first.Path, SHA256: strings.ToUpper(first.SHA256)}} {
		report, err := Verify(ctx, ref)
		check(t, err)
		if report.ID != "demo" || report.SHA256 != strings.ToLower(ref.SHA256) {
			t.Fatal(report)
		}
		dest := filepath.Join(t.TempDir(), "nested", "install")
		var receipt Receipt
		got, err := Pull(ctx, ref, PullOptions{Dest: dest, BeforeInstall: func(r Receipt) error {
			if _, err := os.Stat(r.Path); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("install preceded journal")
			}
			data, err := json.Marshal(r)
			check(t, err)
			return json.Unmarshal(data, &receipt)
		}})
		check(t, err)
		if got.SHA256 != report.SHA256 || receipt.SHA256 != v.SHA256 {
			t.Fatalf("digest mismatch %+v %+v", got, receipt)
		}
		check(t, runtime.VerifyLock(dest))
		if _, err := Pull(ctx, ref, PullOptions{Dest: dest}); !errors.Is(err, fs.ErrExist) {
			t.Fatalf("overwrote installation: %v", err)
		}
		check(t, Undo(ctx, receipt))
		check(t, Undo(ctx, receipt))
		if _, err := os.Stat(dest); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("package still exists")
		}
	}
}

func TestPreviewAndIntegrity(t *testing.T) {
	ctx := t.Context()
	dir := project(t)
	mod := filepath.Join(dir, "mod.toml")
	writeManifest := func(data string) {
		t.Helper()
		check(t, os.WriteFile(mod, []byte(data), 0600))
		check(t, runtime.WriteLock(dir))
	}
	writeManifest("[mod]\nid='preview'\nschema=3\ncapabilities=['net:EXAMPLE.org','dom','net:example.org','graph']\n")
	v, err := Verify(ctx, PackageRef{Source: dir})
	check(t, err)
	if !slices.Equal(v.Capabilities.Hosts, []string{"example.org"}) || !slices.Equal(v.Capabilities.Requested, []string{"dom", "graph", "net:example.org"}) {
		t.Fatal(v)
	}
	writeManifest("[mod]\nid='legacy'\ncapabilities=['net']\n")
	v, err = Verify(ctx, PackageRef{Source: dir})
	check(t, err)
	if !slices.Equal(v.Capabilities.Requested, []string{"dom", "net"}) || !slices.Equal(v.Capabilities.Hosts, []string{"*"}) {
		t.Fatal(v)
	}
	writeManifest("[mod]\nid='preview'\nschema=3\ncapabilities=['graph']\n")
	if _, err := Verify(ctx, PackageRef{Source: dir}); !errors.Is(err, sandbox.ErrDenied) {
		t.Fatalf("ungranted DOM entry was accepted: %v", err)
	}
	writeManifest("oops")
	if _, err := Verify(ctx, PackageRef{Source: dir}); err == nil {
		t.Fatal("invalid manifest accepted with valid lock")
	}
	writeManifest("[mod]\nid='preview'\nschema=3\ncapabilities=['dom']\n")
	p, err := Pack(ctx, dir, "")
	check(t, err)
	for _, ref := range []PackageRef{
		{Source: dir, SHA256: "not-hex"}, {Source: dir, SHA256: strings.Repeat("a", 64)},
		{Source: p.Path, SHA256: strings.Repeat("0", 64)}, {Source: mod},
		{Source: filepath.Join(t.TempDir(), "missing")}, {Source: "http://127.0.0.1/"}, {Source: "\\\\server\\share"},
	} {
		dest := filepath.Join(t.TempDir(), "new")
		if _, err := Pull(ctx, ref, PullOptions{Dest: dest, BeforeInstall: func(Receipt) error { t.Fatal("invalid package reached WAL"); return nil }}); err == nil {
			t.Fatal("accepted", ref)
		}
		if _, err := os.Stat(dest); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("failed pull published files")
		}
	}
	check(t, os.WriteFile(filepath.Join(dir, "mod.js"), []byte("changed"), 0600))
	if _, err := Pack(ctx, dir, filepath.Join(t.TempDir(), "changed.tar.gz")); err == nil {
		t.Fatal("tampered package packed")
	}
	check(t, os.Remove(filepath.Join(dir, "voodoo.lock")))
	if _, err := Verify(ctx, PackageRef{Source: dir}); err == nil {
		t.Fatal("unlocked package accepted")
	}
}

func TestInstallSafety(t *testing.T) {
	ctx := t.Context()
	src := project(t)
	dest := filepath.Join(t.TempDir(), "install")
	ref := PackageRef{Source: src}
	var receipt Receipt
	opts := PullOptions{Dest: dest, BeforeInstall: func(r Receipt) error { receipt = r; return nil }}
	_, err := Pull(ctx, ref, opts)
	check(t, err)
	entry := filepath.Join(dest, "mod.js")
	original := read(t, entry)
	lastLock := read(t, filepath.Join(dest, "voodoo.lock"))
	check(t, os.WriteFile(entry, []byte("user data"), 0600))
	for _, relock := range []bool{false, true} {
		if relock {
			check(t, runtime.WriteLock(dest))
		}
		if err := Undo(ctx, receipt); !errors.Is(err, ErrChanged) || string(read(t, entry)) != "user data" {
			t.Fatalf("removed changed package: %v", err)
		}
	}
	check(t, os.WriteFile(entry, original, 0600))
	check(t, os.WriteFile(filepath.Join(dest, "voodoo.lock"), lastLock, 0600))
	extra := filepath.Join(dest, "extra")
	check(t, os.Mkdir(extra, 0700))
	if err := Undo(ctx, receipt); !errors.Is(err, ErrChanged) {
		t.Fatalf("removed new directory: %v", err)
	}
	check(t, os.Remove(extra))
	moved := dest + "-saved"
	check(t, os.Rename(dest, moved))
	_, err = Pull(ctx, ref, PullOptions{Dest: dest})
	check(t, err)
	if err := Undo(ctx, receipt); !errors.Is(err, ErrChanged) {
		t.Fatalf("removed replacement: %v", err)
	}
	check(t, runtime.VerifyLock(dest))
	// A crash after recording the claim but before publishing the directory.
	check(t, os.Rename(moved, filepath.Join(filepath.Dir(dest), receipt.Stage)))
	check(t, Undo(ctx, receipt))
	check(t, runtime.VerifyLock(dest))
	receipt.Stage = "../unrelated"
	if err := Undo(ctx, receipt); err == nil {
		t.Fatal("accepted invalid receipt")
	}
}

func TestInstallFailures(t *testing.T) {
	dir := project(t)
	ref := PackageRef{Source: dir}
	ctx := t.Context()
	dest := filepath.Join(t.TempDir(), "dest")
	stopped := errors.New("journal unavailable")
	if _, err := Pull(ctx, ref, PullOptions{Dest: dest, BeforeInstall: func(Receipt) error { return stopped }}); !errors.Is(err, stopped) {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	defer cancel()
	var aborted int
	if _, err := Pull(cancelled, ref, PullOptions{Dest: dest, BeforeInstall: func(Receipt) error { cancel(); return nil }, Abort: func() error { aborted++; return nil }}); !errors.Is(err, context.Canceled) || aborted != 1 {
		t.Fatalf("cancellation missed WAL abort: %v %d", err, aborted)
	}
	if entries, err := os.ReadDir(filepath.Dir(dest)); err != nil || len(entries) != 0 {
		t.Fatalf("staged files left behind: %v %v", entries, err)
	}
	if _, err := Pull(ctx, ref, PullOptions{Dest: dest, BeforeInstall: func(r Receipt) error { return os.Mkdir(r.Path, 0700) }, Abort: func() error { aborted++; return nil }}); err == nil || aborted != 2 {
		t.Fatalf("raced destination replaced or failed to release claim: %v", err)
	}
	if _, err := Verify(cancelled, ref); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Pull(cancelled, ref, PullOptions{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := Undo(cancelled, Receipt{}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := Init(cancelled, dir, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	for _, bad := range []string{dir, "", "http://example.org/file", filepath.Join(t.TempDir(), "NUL")} {
		if _, err := Init(ctx, bad, "x"); err == nil {
			t.Fatal("accepted init destination", bad)
		}
	}
	if _, err := Init(ctx, filepath.Join(t.TempDir(), "test"), "../bad"); err == nil {
		t.Fatal("invalid id")
	}
	if _, err := Pull(ctx, ref, PullOptions{Dest: filepath.Join(dir, "child")}); err == nil {
		t.Fatal("installed recursively")
	}
	for _, bad := range []string{dir, filepath.Join(dir, "self.tar.gz")} {
		if _, err := Pack(ctx, dir, bad); err == nil {
			t.Fatal("accepted pack destination", bad)
		}
	}
	for _, bad := range []string{"", filepath.Join(dir, "mod.toml")} {
		if _, err := Pack(ctx, bad, ""); err == nil {
			t.Fatal("accepted pack source", bad)
		}
	}
}
func TestChangedStageRetainsJournal(t *testing.T) {
	src, parent := project(t), t.TempDir()
	dest := filepath.Join(parent, "dest")
	var stage string
	aborted := false
	_, err := Pull(t.Context(), PackageRef{Source: src}, PullOptions{
		Dest: dest,
		BeforeStage: func(r Receipt) error {
			stage = filepath.Join(filepath.Dir(r.Path), r.Stage)
			return nil
		},
		BeforeInstall: func(r Receipt) error {
			if r.SHA256 == "" || filepath.Base(stage) != r.Stage {
				t.Fatal("missing staged digest or identity")
			}
			return os.WriteFile(filepath.Join(stage, "mod.js"), []byte("new edit"), 0600)
		},
		Abort: func() error { aborted = true; return nil },
	})
	if !errors.Is(err, ErrChanged) || aborted || string(read(t, filepath.Join(stage, "mod.js"))) != "new edit" {
		t.Fatalf("lost edited stage or its claim: abort=%t err=%v", aborted, err)
	}
	if _, err := os.Lstat(dest); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("published changed stage", err)
	}
}

func TestConcurrentPublication(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	src := project(t)
	dest := filepath.Join(t.TempDir(), "raced")
	const writers = 6
	ready := make(chan struct{}, writers)
	run := make(chan struct{})
	results := make(chan error, writers)
	for range writers {
		go func() {
			_, err := Pull(ctx, PackageRef{Source: src}, PullOptions{Dest: dest, BeforeInstall: func(Receipt) error {
				ready <- struct{}{}
				select {
				case <-run:
					return nil
				case <-ctx.Done():
					return ctx.Err()
				}
			}})
			results <- err
		}()
	}
	for range writers {
		select {
		case <-ready:
		case err := <-results:
			t.Fatalf("install did not reach publication: %v", err)
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	close(run)
	success := 0
	for range writers {
		if err := <-results; err == nil {
			success++
		}
	}
	check(t, runtime.VerifyLock(dest))
	if files, err := os.ReadDir(filepath.Dir(dest)); success != 1 || err != nil || len(files) != 1 {
		t.Fatalf("winners=%d entries=%v error=%v", success, files, err)
	}
}

func TestInvalidReceiptDoesNotTouchData(t *testing.T) {
	ctx := t.Context()
	dir := project(t)
	dest := filepath.Join(t.TempDir(), "installed")
	var r Receipt
	_, err := Pull(ctx, PackageRef{Source: dir}, PullOptions{Dest: dest, BeforeInstall: func(got Receipt) error { r = got; return nil }})
	check(t, err)
	for _, edit := range []func(*Receipt){
		func(r *Receipt) { r.Path = "relative" },
		func(r *Receipt) { r.Stage = tempPrefix + "../attack" },
		func(r *Receipt) { r.Identity = "wrong" },
		func(r *Receipt) { r.SHA256 = strings.Repeat("0", 64) },
	} {
		bad := r
		edit(&bad)
		if err := Undo(ctx, bad); err == nil {
			t.Fatalf("accepted modified receipt %+v", bad)
		}
		check(t, runtime.VerifyLock(dest))
	}
	lock := filepath.Join(dest, "voodoo.lock")
	check(t, os.Remove(lock))
	if err := Undo(ctx, r); !errors.Is(err, ErrChanged) {
		t.Fatal(err)
	}
	check(t, runtime.WriteLock(dest))
	check(t, Undo(ctx, r))
	check(t, os.WriteFile(dest, []byte("replacement"), 0600))
	if err := Undo(ctx, r); !errors.Is(err, ErrChanged) || string(read(t, dest)) != "replacement" {
		t.Fatal(err)
	}
}

func TestResumePartialDeletion(t *testing.T) {
	ctx := t.Context()
	src := project(t)
	dest := filepath.Join(t.TempDir(), "installed")
	var r Receipt
	_, err := Pull(ctx, PackageRef{Source: src}, PullOptions{Dest: dest, BeforeInstall: func(receipt Receipt) error { r = receipt; return nil }})
	check(t, err)
	tomb := filepath.Join(filepath.Dir(dest), r.Stage+".deleting")
	check(t, os.Rename(dest, tomb))
	check(t, os.Remove(filepath.Join(tomb, "voodoo.lock")))
	check(t, os.WriteFile(dest, []byte("replacement"), 0600))
	check(t, Undo(ctx, r))
	if _, err := os.Stat(tomb); !errors.Is(err, fs.ErrNotExist) || string(read(t, dest)) != "replacement" {
		t.Fatal("could not safely resume pending deletion")
	}
}

func TestBlockedDestinationsAndPins(t *testing.T) {
	ctx := t.Context()
	dir := project(t)
	blocked := filepath.Join(dir, "mod.js", "child")
	if _, err := Init(ctx, blocked, "demo"); err == nil {
		t.Fatal("ignored non-directory parent")
	}
	if _, err := Pack(ctx, dir, blocked+".tar.gz"); err == nil {
		t.Fatal("ignored blocked output")
	}
	if _, err := Verify(ctx, PackageRef{Source: dir, SHA256: strings.Repeat("z", 64)}); err == nil {
		t.Fatal("accepted malformed pin")
	}
	if _, err := Verify(ctx, PackageRef{Source: "gh:broken"}); err == nil {
		t.Fatal("accepted malformed GitHub source")
	}
	stop, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := Pack(stop, dir, ""); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := audit(stop, dir); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := stage(stop, PackageRef{Source: dir}, dir, nil, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, _, err := stage(ctx, PackageRef{Source: dir}, blocked, nil, false); err == nil {
		t.Fatal("accepted invalid stage root")
	}
	if _, err := treeDigest(ctx, blocked); err == nil {
		t.Fatal("digest on invalid root")
	}
}
