package electron

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

func buildTestAsar(t *testing.T, path string, pkgJSON string, extra map[string][]byte) {
	t.Helper()
	files := map[string]json.RawMessage{}
	var payload []byte

	addFile := func(name string, content []byte) {
		entry, err := makeAsarFileEntry(content, int64(len(payload)))
		if err != nil {
			t.Fatalf("makeAsarFileEntry(%s): %v", name, err)
		}
		files[name] = entry
		payload = append(payload, content...)
	}

	addFile("package.json", []byte(pkgJSON))
	for name, content := range extra {
		addFile(name, content)
	}

	framedHeader, err := encodeAsarPickle(asarHeader{Files: files})
	if err != nil {
		t.Fatalf("encodeAsarPickle: %v", err)
	}

	out := append(framedHeader, payload...)
	if err := os.WriteFile(path, out, 0o644); err != nil {
		t.Fatalf("write test asar: %v", err)
	}
}

func TestAsarPatchAlignmentIdempotentAndUndo(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("LOCALAPPDATA", filepath.Join(dir, "localappdata"))

	// Vary package.json & extra entry name lengths across all 4 Pickle mod-4 alignments.
	for i, mainName := range []string{"a.js", "ab.js", "abc.js", "abcd.js"} {
		asarPath := filepath.Join(dir, "app_"+string(rune('0'+i))+".asar")
		pkg := `{"name":"sample","main":"` + mainName + `"}`
		origMainBytes := []byte("console.log('orig main');\n")
		buildTestAsar(t, asarPath, pkg, map[string][]byte{
			mainName: origMainBytes,
		})

		origSHA, err := fileSHA256(asarPath)
		if err != nil {
			t.Fatalf("orig fileSHA256: %v", err)
		}

		app := target.App{
			ID:       "sample-" + string(rune('0'+i)),
			AsarPath: asarPath,
			Fuses: target.FuseProfile{
				Present:       true,
				Version:       1,
				Raw:           "001000011",
				AsarIntegrity: target.FuseDisabled,
			},
		}

		drv := New()
		script1 := filepath.Join(dir, "mod1.js")
		if err := os.WriteFile(script1, []byte("window.__m = 1;"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := drv.Inject(t.Context(), app, target.InjectOptions{
			ScriptPath: script1, Mode: target.ModeAsar, Attach: target.AttachOptions{Isolated: true},
		}); err == nil || !strings.Contains(err.Error(), "--isolated") {
			t.Fatalf("isolated installation patch: %v", err)
		}
		res1, err := drv.Inject(context.Background(), app, target.InjectOptions{
			ScriptPath: script1,
			Mode:       target.ModeAsar,
		})
		if err != nil {
			t.Fatalf("first Inject(--asar): %v", err)
		}
		if res1.Patch == nil || res1.Patch.OrigSHA256 != origSHA {
			t.Fatalf("unexpected patch record: %+v", res1.Patch)
		}

		// Verify header integrity, original main payload preserved, and new package.json points to __voodoo_boot.js.
		hdr, dataBase, sz, patchedPkg, err := parseAsarLayout(asarPath)
		if err != nil {
			t.Fatalf("parseAsarLayout after patch: %v", err)
		}
		if _, ok := hdr.Files[asarBootName]; !ok {
			t.Fatalf("expected %s in patched ASAR", asarBootName)
		}
		if !strings.Contains(string(patchedPkg), asarBootName) {
			t.Fatalf("patched package.json missing %s: %s", asarBootName, string(patchedPkg))
		}
		var origEntry asarFileEntry
		if err := json.Unmarshal(hdr.Files[mainName], &origEntry); err != nil {
			t.Fatal(err)
		}
		if origEntry.Integrity == nil || origEntry.Integrity.Hash != cdp.SHA256(origMainBytes) {
			t.Fatalf("original main entry integrity altered: %+v", origEntry.Integrity)
		}
		if dataBase >= sz {
			t.Fatalf("unexpected dataBase=%d size=%d", dataBase, sz)
		}

		// Second patch must source from .orig.bak cleanly without clobbering OrigSHA256.
		script2 := filepath.Join(dir, "mod2.js")
		if err := os.WriteFile(script2, []byte("window.__m = 2;"), 0o644); err != nil {
			t.Fatal(err)
		}
		res2, err := drv.Inject(context.Background(), app, target.InjectOptions{
			ScriptPath: script2,
			Mode:       target.ModeAsar,
		})
		if err != nil {
			t.Fatalf("second Inject(--asar): %v", err)
		}
		if res2.Patch.OrigSHA256 != origSHA {
			t.Fatalf("second patch overwrote OrigSHA256: got %s want %s", res2.Patch.OrigSHA256, origSHA)
		}

		if err := target.SaveSession(target.Session{AppID: app.ID, Isolated: true}); err != nil {
			t.Fatal(err)
		}
		if _, err := drv.Undo(t.Context(), app, target.UndoOptions{Isolated: true}); err == nil {
			t.Fatal("isolated undo accepted an offline installation patch")
		}
		if sha, err := fileSHA256(asarPath); err != nil || sha != res2.Patch.PatchedSHA256 {
			t.Fatalf("isolated undo modified installation: %s, %v", sha, err)
		}

		// Plain undo must still restore the original SHA-256 and remove .orig.bak.
		undoRes, err := drv.Undo(context.Background(), app, target.UndoOptions{})
		if err != nil {
			t.Fatalf("Undo: %v", err)
		}
		if undoRes.Isolated || undoRes.OrigSHA256 != origSHA {
			t.Fatalf("undo OrigSHA256 = %s, want %s", undoRes.OrigSHA256, origSHA)
		}
		restoredSHA, err := fileSHA256(asarPath)
		if err != nil {
			t.Fatal(err)
		}
		if restoredSHA != origSHA {
			t.Fatalf("restored SHA-256 = %s, want %s", restoredSHA, origSHA)
		}
		if _, err := os.Stat(asarPath + ".orig.bak"); !os.IsNotExist(err) {
			t.Fatalf("expected .orig.bak removed after Undo")
		}
	}
}

func TestAsarIntegrityFuseRefusal(t *testing.T) {
	dir := t.TempDir()
	asarPath := filepath.Join(dir, "app.asar")
	buildTestAsar(t, asarPath, `{"name":"gemini","main":"main.js"}`, map[string][]byte{
		"main.js": []byte("console.log('gemini');"),
	})
	origSHA, err := fileSHA256(asarPath)
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(dir, "mod.js")
	if err := os.WriteFile(scriptPath, []byte("console.log(1);"), 0o644); err != nil {
		t.Fatal(err)
	}

	app := target.App{
		ID:       "gemini",
		AsarPath: asarPath,
		Fuses: target.FuseProfile{
			Present:             true,
			Version:             1,
			Raw:                 "010011001",
			AsarIntegrity:       target.FuseEnabled,
			OnlyLoadAppFromAsar: target.FuseEnabled,
		},
	}

	drv := New()
	if _, err := drv.Inject(context.Background(), app, target.InjectOptions{
		ScriptPath: scriptPath,
		Mode:       target.ModeAsar,
	}); err == nil || !strings.Contains(err.Error(), "AsarIntegrity") {
		t.Fatalf("expected AsarIntegrity refusal error, got: %v", err)
	}

	afterSHA, err := fileSHA256(asarPath)
	if err != nil {
		t.Fatal(err)
	}
	if afterSHA != origSHA {
		t.Fatalf("file modified despite fuse refusal")
	}
	if _, err := os.Stat(asarPath + ".orig.bak"); !os.IsNotExist(err) {
		t.Fatalf("backup file created despite fuse refusal")
	}
}
