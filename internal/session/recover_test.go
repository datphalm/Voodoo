package session

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/journal"
	"voodoo/internal/pkgmgr"
	"voodoo/internal/sidecar"
)

func isolatedData(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "APPDATA", "HOME", "XDG_CONFIG_HOME"} {
		t.Setenv(key, root)
	}
	return root
}

func TestPackageRecovery(t *testing.T) {
	ctx := t.Context()
	root := isolatedData(t)
	src := filepath.Join(root, "project")
	dest := filepath.Join(root, "installed")
	if _, err := Recover(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := pkgmgr.Init(ctx, src, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := Pull(ctx, pkgmgr.PackageRef{Source: src, SHA256: "bad"}, dest); err == nil {
		t.Fatal("invalid digest accepted")
	}
	wal := journal.Default()
	if claims, err := wal.Pending(ctx); err != nil || len(claims) != 0 {
		t.Fatalf("staging claim leaked: %v %v", claims, err)
	}
	pull := func() {
		t.Helper()
		if _, err := Pull(ctx, pkgmgr.PackageRef{Source: src}, dest); err != nil {
			t.Fatal(err)
		}
	}
	checkRemoved := func() {
		t.Helper()
		if _, err := os.Stat(dest); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("package left behind")
		}
	}
	pull()
	lock, err := sidecar.LockStopped()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(ctx); err == nil {
		t.Error("recovered while active")
	}
	lock.Close()
	changed := filepath.Join(dest, "notes.txt")
	if err := os.WriteFile(changed, []byte("local edits"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Recover(ctx); !errors.Is(err, pkgmgr.ErrChanged) {
		t.Fatalf("removed modified package: %v", err)
	}
	if err := os.Remove(changed); err != nil {
		t.Fatal(err)
	}
	report, err := Recover(ctx)
	if err != nil || len(report.Recovered) != 1 {
		t.Fatalf("recovery: %+v %v", report, err)
	}
	checkRemoved()
	report, err = Recover(ctx)
	if err != nil || len(report.Recovered) != 0 {
		t.Fatalf("second recovery: %+v %v", report, err)
	}
	pull()
	if err := undoPackages(ctx); err != nil {
		t.Fatal(err)
	}
	checkRemoved()
}

func TestRestoreRejectsMalformedReceipts(t *testing.T) {
	isolatedData(t)
	for _, kind := range []string{"asar", "android", "audio", "fsclip", "package", "uia", "mods", "graph", "trace", "shader", "graft", "layer", "pipe", "watch", "unknown"} {
		if err := restore(t.Context(), journal.ResourceClaim{Kind: kind}); err == nil {
			t.Errorf("restored invalid %s claim", kind)
		}
	}
	w := workspace{id: "local", claims: make(map[string]string)}
	for _, kind := range []string{"graft", "layer", "pipe/test"} {
		if err := w.track(t.Context(), kind); err != nil {
			t.Fatal(err)
		}
		if err := w.track(t.Context(), kind); err == nil {
			t.Fatal("duplicate claim")
		}
		if err := w.discharge(kind); err != nil {
			t.Fatal(err)
		}
		if err := w.discharge(kind); err != nil {
			t.Fatal(err)
		}
	}
}
