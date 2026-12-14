package electron

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"voodoo/internal/cdp"
	"voodoo/internal/journal"
	"voodoo/internal/target"
)

func privateData(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, key := range []string{"LOCALAPPDATA", "XDG_CONFIG_HOME", "APPDATA", "HOME"} {
		t.Setenv(key, root)
	}
	return root
}

func put(t *testing.T, path string, b []byte) {
	t.Helper()
	if err := os.WriteFile(path, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestPatchRecovery(t *testing.T) {
	for _, kind := range []string{"asar", "unpacked"} {
		t.Run(kind, func(t *testing.T) {
			dir, ctx := privateData(t), t.Context()
			d := New()
			app := target.App{ID: "owned", Kind: target.KindElectron, ResourcesDir: dir}
			const manifest = `{"name":"demo","type":"module","version":"1.25"}`
			path := filepath.Join(dir, "app.asar")
			if kind == "asar" {
				app.AsarPath = path
				buildTestAsar(t, path, manifest, map[string][]byte{"index.js": []byte("export default 1")})
			} else {
				app.HasUnpackedApp = true
				path = filepath.Join(dir, "app", "package.json")
				if err := os.Mkdir(filepath.Dir(path), 0700); err != nil {
					t.Fatal(err)
				}
				put(t, path, []byte(manifest))
			}
			opts := target.InjectOptions{Mode: target.ModeAsar, ScriptPath: filepath.Join(dir, "demo.js"), DryRun: true}
			put(t, opts.ScriptPath, []byte("void 0"))
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			dry, err := d.Inject(ctx, app, opts)
			if err != nil || !dry.DryRun || dry.Patch.OrigSHA256 != cdp.SHA256(original) {
				t.Fatal(dry, err)
			}
			if _, err := os.Stat(dry.Patch.BackupPath); !os.IsNotExist(err) {
				t.Fatal("dry-run wrote backup", err)
			}
			opts.DryRun = false
			wal := journal.Default()
			wal.Restore = RecoverPatch
			var r *target.PatchRecord
			for _, script := range []string{"void 1", "void 2"} {
				put(t, opts.ScriptPath, []byte(script))
				res, err := d.Inject(ctx, app, opts)
				if err != nil {
					t.Fatal(err)
				}
				r = res.Patch
				if r.OrigSHA256 != cdp.SHA256(original) {
					t.Fatal("lost original")
				}
				if _, err := d.Inject(ctx, app, target.InjectOptions{Mode: opts.Mode, ScriptPath: opts.ScriptPath, DryRun: true}); err != nil {
					t.Fatal(err)
				}
			}
			pending, err := wal.Pending(ctx)
			if err != nil || len(pending) != 1 || pending[0].Kind != "asar" {
				t.Fatal(pending, err)
			}
			patched, err := os.ReadFile(path)
			if err != nil || cdp.SHA256(patched) != r.PatchedSHA256 {
				t.Fatal("bad patch", err)
			}
			put(t, r.BackupPath, []byte("modified"))
			if _, err := d.Inject(ctx, app, opts); err == nil {
				t.Fatal("invalid backup re-used")
			}
			if _, err := d.Undo(ctx, app, target.UndoOptions{}); err == nil {
				t.Fatal("invalid backup restored")
			}
			put(t, r.BackupPath, original)
			if r.BootFilePath != "" {
				boot, err := os.ReadFile(r.BootFilePath)
				if err != nil || !bytes.Contains(boot, []byte("await import")) {
					t.Fatal("ESM", err)
				}
				put(t, r.BootFilePath, []byte("foreign"))
				if _, err := wal.Recover(ctx); err == nil {
					t.Fatal("deleted a changed boot file")
				}
				put(t, r.BootFilePath, boot)
			}
			put(t, path, []byte("independent update"))
			if _, err := d.Inject(ctx, app, opts); err == nil {
				t.Fatal("overwrote update")
			}
			if rr, err := wal.Recover(ctx); err == nil || len(rr.Failed) != 1 {
				t.Fatal(rr, err)
			}
			if b, _ := os.ReadFile(path); string(b) != "independent update" {
				t.Fatal("clobbered update")
			}
			put(t, path, patched)
			if err := target.DeletePatch(app.ID); err != nil {
				t.Fatal(err)
			}
			for _, n := range []int{1, 0} {
				rr, err := wal.Recover(ctx)
				if err != nil || len(rr.Recovered) != n || len(rr.Failed) != 0 {
					t.Fatal(rr, err)
				}
			}
			if err := RecoverPatch(ctx, pending[0]); err != nil {
				t.Fatal("replayed receipt", err)
			}
			if restored, err := os.ReadFile(path); err != nil || !bytes.Equal(original, restored) {
				t.Fatal("restore", err)
			}
			if _, err := os.Stat(r.BackupPath); !os.IsNotExist(err) {
				t.Fatal("backup remained")
			}
			if _, err := d.Undo(ctx, app, target.UndoOptions{}); err == nil {
				t.Fatal("reported phantom patch")
			}
			if _, err := d.Inject(ctx, app, opts); err != nil {
				t.Fatal(err)
			}
			if err := target.DeletePatch(app.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := d.Undo(ctx, app, target.UndoOptions{}); err != nil {
				t.Fatal("legacy undo", err)
			}
			if p, err := wal.Pending(ctx); err != nil || len(p) != 0 {
				t.Fatal(p, err)
			}
		})
	}
}

func TestPatchCommitFailureRestoresBytes(t *testing.T) {
	path := filepath.Join(privateData(t), "package.json")
	old, newData := []byte(`{"name":"before"}`), []byte(`{"name":"after"}`)
	put(t, path, old)
	r := target.PatchRecord{AppID: "owned", TargetPath: path, BackupPath: path + ".orig.bak", OrigSHA256: cdp.SHA256(old), PatchedSHA256: cdp.SHA256(newData)}
	err := commitPatch(t.Context(), r, func() error {
		pending, err := journal.Default().Pending(t.Context())
		if err != nil || len(pending) != 1 {
			t.Fatal("changed before claim", err)
		}
		put(t, path, newData)
		return os.ErrPermission
	})
	if !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || !bytes.Equal(got, old) {
		t.Fatal("transaction not restored", err)
	}
	if p, err := journal.Default().Pending(t.Context()); err != nil || len(p) != 0 {
		t.Fatal(p, err)
	}
	if err := writeVerified(path, bytes.NewReader(old), "wrong"); err == nil {
		t.Fatal("bad digest")
	}
	if err := RecoverPatch(t.Context(), journal.ResourceClaim{}); err == nil {
		t.Fatal("empty receipt")
	}
	canceled, cancel := context.WithCancel(t.Context())
	cancel()
	if err := (patchReceipt{PatchRecord: r}).restore(canceled); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := (patchReceipt{}).restore(t.Context()); err == nil {
		t.Fatal("unsafe paths")
	}
	r.BootFilePath = filepath.Join(filepath.Dir(path), asarBootName)
	put(t, r.BootFilePath, []byte("foreign"))
	if err := commitPatch(t.Context(), r, func() error { t.Fatal("overwrote foreign file"); return nil }); err == nil {
		t.Fatal("boot collision")
	}
}

func TestMalformedPackageBoundaries(t *testing.T) {
	dir := privateData(t)
	path := filepath.Join(dir, "app.asar")
	script := filepath.Join(dir, "mod.js")
	put(t, script, []byte("void 0"))
	d, ctx := New(), t.Context()
	app := target.App{ID: "invalid", AsarPath: path}
	for _, opts := range []target.InjectOptions{{Mode: target.ModeAsar, Watch: true}, {Mode: target.ModeAsar, ScriptPath: path}, {Mode: target.ModeAsar, ScriptPath: script, DryRun: true}} {
		if _, err := d.Inject(ctx, app, opts); err == nil {
			t.Fatal("missing ASAR")
		}
	}
	if _, _, _, _, err := parseAsarLayout(path); err == nil {
		t.Fatal("missing file")
	}
	for _, raw := range [][]byte{nil, make([]byte, 16), []byte("not an ASAR archive")} {
		put(t, path, raw)
		if _, err := d.Inject(ctx, app, target.InjectOptions{Mode: target.ModeAsar, ScriptPath: script, DryRun: true}); err == nil {
			t.Fatal("invalid dry-run")
		}
	}
	for _, raw := range []string{"", `null`, `"text"`, `{"offset":"-1","size":1}`, `{"offset":"9223372036854775807","size":16777217}`, `{"offset":"0","size":10}`} {
		h := asarHeader{Files: map[string]json.RawMessage{}}
		if raw != "" {
			h.Files["package.json"] = json.RawMessage(raw)
		}
		data, err := encodeAsarPickle(h)
		if err != nil {
			t.Fatal(err)
		}
		put(t, path, data)
		if _, _, _, _, err := parseAsarLayout(path); err == nil {
			t.Fatalf("accepted %q", raw)
		}
		if info := InspectResources(dir); info.Name != "" {
			t.Fatal(info)
		}
	}
	for _, bad := range []string{"null", "{", `{"main":"__voodoo_boot.js"}`} {
		buildTestAsar(t, path, bad, nil)
		if _, err := d.Inject(ctx, app, target.InjectOptions{Mode: target.ModeAsar, ScriptPath: script}); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	if _, err := os.Stat(path + ".orig.bak"); !os.IsNotExist(err) {
		t.Fatal("backup after invalid input")
	}
	if _, err := makeAsarFileEntry(nil, 0); err != nil {
		t.Fatal(err)
	}
	if _, err := encodeAsarPickle(asarHeader{Files: map[string]json.RawMessage{"bad": json.RawMessage("{")}}); err == nil {
		t.Fatal("invalid index")
	}
	if _, err := fileSHA256(dir); err == nil {
		t.Fatal("hashed directory")
	}
	if _, err := readPackage(path + ".missing"); err == nil {
		t.Fatal("missing package")
	}

}
