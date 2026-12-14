package electron

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"voodoo/internal/cdp"
	"voodoo/internal/journal"
	"voodoo/internal/target"
)

func TestUndoAfterMissingPatchIndexAuthenticatesBackup(t *testing.T) {
	dir := privateData(t)
	ctx := t.Context()
	app := target.App{ID: "fixture", Kind: target.KindElectron, ResourcesDir: dir, HasUnpackedApp: true}
	path := filepath.Join(dir, "app", "package.json")
	if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	original := []byte(`{"main":"index.js"}`)
	put(t, path, original)
	rec, err := patchUnpackedApp(ctx, app.ID, path, "fixture.js", "void 0")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" {
		for _, p := range []string{path, rec.BackupPath, rec.BootFilePath} {
			if st, err := os.Stat(p); err != nil || st.Mode().Perm() != 0600 {
				t.Fatal("permissions broadened", p, st, err)
			}
		}
	}
	// A crash between renaming package.json and persisting patches.json
	// leaves the signed claim as the only copy of the expected digest.
	if err := target.DeletePatch(app.ID); err != nil {
		t.Fatal(err)
	}
	changed := []byte(`{"main":"other.js"}`)
	put(t, rec.BackupPath, changed)
	d := New()
	if _, err := d.Undo(ctx, app, target.UndoOptions{}); err == nil {
		t.Fatal("learned digest from modified backup")
	}
	if sha, err := fileSHA256(path); err != nil || sha != rec.PatchedSHA256 {
		t.Fatal("modified live file", sha, err)
	}
	if got, err := os.ReadFile(rec.BackupPath); err != nil || !bytes.Equal(got, changed) {
		t.Fatal("modified backup", err)
	}
	if claims, err := journal.Default().Pending(ctx); err != nil || len(claims) != 1 {
		t.Fatal("lost recovery receipt", claims, err)
	}
	put(t, rec.BackupPath, original)
	if _, err := d.Undo(ctx, app, target.UndoOptions{}); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, original) {
		t.Fatal("did not restore original", err)
	}
	if st, err := os.Stat(path); err != nil || runtime.GOOS != "windows" && st.Mode().Perm() != 0600 {
		t.Fatal("restore permissions", st, err)
	}
	if claims, err := journal.Default().Pending(ctx); err != nil || len(claims) != 0 {
		t.Fatal(claims, err)
	}
}

func TestRecoveryCannotInterleaveInstallation(t *testing.T) {
	dir := privateData(t)
	path := filepath.Join(dir, "package.json")
	before, after := []byte("before"), []byte("after")
	put(t, path, before)
	rec := target.PatchRecord{AppID: "fixture", TargetPath: path, BackupPath: path + ".orig.bak", OrigSHA256: cdp.SHA256(before), PatchedSHA256: cdp.SHA256(after)}
	ctx := t.Context()
	wal := journal.Default()
	wal.Restore = RecoverPatch
	err := commitPatch(ctx, rec, func() error {
		if _, err := wal.Recover(ctx); err == nil {
			t.Fatal("recovered a transaction still in progress")
		}
		if err := commitPatch(ctx, rec, func() error { t.Fatal("competing patch"); return nil }); err == nil {
			t.Fatal("overwrote another writer's claim")
		}
		put(t, path, after)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if report, err := wal.Recover(ctx); err != nil || len(report.Recovered) != 1 {
		t.Fatal("writer lock outlived transaction", report, err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, before) {
		t.Fatal("lost original", err)
	}
}

func TestBackupPublicationCannotClobber(t *testing.T) {
	dir := privateData(t)
	path := filepath.Join(dir, "package.json")
	original := []byte(`{"main":"index.js"}`)
	backup := path + ".orig.bak"
	put(t, path, original)
	put(t, backup, []byte("independent backup"))
	if err := copyFileVerified(path, backup, cdp.SHA256(original)); !errors.Is(err, os.ErrExist) {
		t.Fatal("expected backup collision", err)
	}
	if got, err := os.ReadFile(backup); err != nil || string(got) != "independent backup" {
		t.Fatal("overwrote backup", err)
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 2 {
		t.Fatal("staged file leaked", files, err)
	}
}
