package electron

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

const (
	asarBootName  = "__voodoo_boot.js"
	asarBlockSize = 4 * 1024 * 1024
)

type asarIntegrity struct {
	Algorithm string   `json:"algorithm"`
	Hash      string   `json:"hash"`
	BlockSize int      `json:"blockSize"`
	Blocks    []string `json:"blocks"`
}

type asarFileEntry struct {
	Size      int            `json:"size"`
	Offset    string         `json:"offset"`
	Integrity *asarIntegrity `json:"integrity,omitempty"`
}

type asarHeader struct {
	Files map[string]json.RawMessage `json:"files"`
}

func ValidatePatchTarget(app target.App) error {
	fuses := app.Fuses
	if !fuses.Present && app.ExePath != "" {
		if readF, err := ReadFuses(app.ExePath); err == nil {
			fuses = readF
		}
	}
	targetDesc := app.AsarPath
	if targetDesc == "" {
		targetDesc = filepath.Join(app.ResourcesDir, "app")
	}
	if fuses.AsarIntegrity == target.FuseEnabled {
		return fmt.Errorf(
			"refusing ASAR modification on %s: Electron Fuse AsarIntegrity is enabled (v%d:%s); patching %s violates embedded binary integrity validation and will break launch — use live CDP injection (`voodoo inject %s <script.js>`) instead",
			app.ID, fuses.Version, fuses.Raw, targetDesc, app.ID,
		)
	}
	if app.AsarPath == "" {
		if !app.HasUnpackedApp {
			return fmt.Errorf("%s has neither app.asar nor an unpacked resources/app directory", app.ID)
		}
		if fuses.OnlyLoadAppFromAsar == target.FuseEnabled {
			return fmt.Errorf("refusing unpacked patch on %s: Electron Fuse OnlyLoadAppFromAsar is enabled (v%d:%s)", app.ID, fuses.Version, fuses.Raw)
		}
	}
	return nil
}

func (d *Driver) Inject(ctx context.Context, app target.App, opts target.InjectOptions) (*target.InjectResult, error) {
	if opts.Mode != target.ModeAsar {
		return d.Runtime.Inject(ctx, app, opts)
	}
	if opts.Attach.Isolated && !opts.DryRun {
		return nil, errors.New("--asar modifies the installation and cannot be used with --isolated")
	}
	if opts.Watch || len(opts.Intercepts) > 0 {
		return nil, errors.New("--watch and intercept rules require live CDP")
	}
	absScript, err := filepath.Abs(opts.ScriptPath)
	if err != nil {
		return nil, err
	}
	scriptBytes, err := os.ReadFile(absScript)
	if err != nil {
		return nil, err
	}

	start := time.Now()
	if err := ValidatePatchTarget(app); err != nil {
		return nil, err
	}

	isAsar := app.AsarPath != ""
	targetPath := app.AsarPath
	if !isAsar {
		targetPath = filepath.Join(app.ResourcesDir, "app", "package.json")
	}
	backupPath := targetPath + ".orig.bak"

	if opts.DryRun {
		src := targetPath
		if _, err := os.Stat(backupPath); err == nil {
			src = backupPath
		}
		origSHA, err := fileSHA256(src)
		if err != nil {
			return nil, err
		}
		if isAsar {
			if _, _, _, _, err := parseAsarLayout(src); err != nil {
				return nil, fmt.Errorf("invalid ASAR %s: %w", src, err)
			}
		}
		return &target.InjectResult{
			AppID:      app.ID,
			Mode:       target.ModeAsar,
			ScriptPath: absScript,
			ElapsedMs:  float64(time.Since(start).Microseconds()) / 1000.0,
			DryRun:     true,
			Patch: &target.PatchRecord{
				AppID:      app.ID,
				TargetPath: targetPath,
				BackupPath: backupPath,
				OrigSHA256: origSHA,
				ScriptPath: absScript,
			},
		}, nil
	}

	relaunched, err := stopRunningForPatch(app, opts.Attach.Relaunch, "resources")
	if err != nil {
		return nil, err
	}

	bundle, err := cdp.Bundle(ctx, app, absScript, scriptBytes, opts.Sidecar)
	if err != nil {
		return nil, err
	}
	var rec target.PatchRecord
	if isAsar {
		rec, err = patchAsarFile(app.ID, targetPath, absScript, bundle)
	} else {
		rec, err = patchUnpackedApp(app.ID, targetPath, absScript, bundle)
	}
	if err != nil {
		return nil, err
	}
	if err := target.SavePatch(rec); err != nil {
		return nil, err
	}
	cdp.ClearStaleAppliedMod(app.ID, false, absScript)

	pid := 0
	if relaunched {
		pid, _, err = cdp.Spawn(app.ExePath, opts.Attach.ExtraArgs, nil)
		if err != nil {
			return nil, fmt.Errorf("patched %s, but relaunch failed: %w", targetPath, err)
		}
	}

	return &target.InjectResult{
		AppID:      app.ID,
		Mode:       target.ModeAsar,
		PID:        pid,
		ScriptPath: absScript,
		ElapsedMs:  float64(time.Since(start).Microseconds()) / 1000.0,
		Patch:      &rec,
	}, nil
}

func (d *Driver) Undo(ctx context.Context, app target.App, opts target.UndoOptions) (*target.UndoResult, error) {
	out, keeperStopped, err := cdp.UndoLive(ctx, app, opts)
	if err != nil {
		return nil, err
	}
	if out.Isolated && (keeperStopped || out.CDPRestoredPages > 0) {
		return out, nil
	}
	if opts.Isolated {
		return nil, fmt.Errorf("no isolated injection for %s", app.ID)
	}
	// A stale isolated session must not hide an offline installation backup.
	out.Isolated = false
	patchRec, hasPatchRec, targetPath, backupPath, bootFilePath := resolveUndoPatchPaths(app)
	if backupPath != "" {
		if _, err := os.Stat(backupPath); err == nil {
			relaunched, err := stopRunningForPatch(app, opts.Relaunch, filepath.Base(targetPath))
			if err != nil {
				return nil, err
			}

			bakSHA, err := fileSHA256(backupPath)
			if err != nil {
				return nil, err
			}
			if hasPatchRec && patchRec.OrigSHA256 != "" && bakSHA != patchRec.OrigSHA256 {
				return nil, fmt.Errorf("backup %s SHA-256 mismatch (got %s, want %s); refusing unsafe rollback", backupPath, bakSHA, patchRec.OrigSHA256)
			}
			if strings.HasSuffix(strings.ToLower(targetPath), ".asar") {
				if _, _, _, _, err := parseAsarLayout(backupPath); err != nil {
					return nil, fmt.Errorf("backup %s failed ASAR header check: %w", backupPath, err)
				}
			}

			tmpRestore := targetPath + ".voodoo.restore"
			if err := copyFileVerified(backupPath, tmpRestore, bakSHA); err != nil {
				_ = os.Remove(tmpRestore)
				return nil, err
			}
			if err := os.Rename(tmpRestore, targetPath); err != nil {
				_ = os.Remove(tmpRestore)
				return nil, err
			}
			_ = os.Remove(backupPath)
			if bootFilePath != "" {
				_ = os.Remove(bootFilePath)
			}
			_ = target.DeletePatch(app.ID)

			out.PatchRestored = targetPath
			out.OrigSHA256 = bakSHA

			if relaunched {
				_, _, _ = cdp.Spawn(app.ExePath, nil, nil)
			}
		}
	}

	if out.CDPRestoredPages == 0 && !keeperStopped && out.PatchRestored == "" {
		return nil, fmt.Errorf("no active live injection or .orig.bak patch found for %s", app.ID)
	}
	if out.PatchRestored != "" {
		_ = target.DeleteAppliedMod(app.ID, false)
	}
	return out, nil
}

func stopRunningForPatch(app target.App, relaunch bool, desc string) (bool, error) {
	if len(app.Running) == 0 {
		return false, nil
	}
	if app.RequiresIsolation() {
		return false, fmt.Errorf("close %s before modifying %s; automatic shutdown is disabled", app.ID, desc)
	}
	if !relaunch {
		return false, fmt.Errorf("%s has %d running process(es) locking %s; close it or re-run with --relaunch", app.ID, len(app.Running), desc)
	}
	if err := terminateAppProcs(app.Running, 2*time.Second); err != nil {
		return false, err
	}
	return true, nil
}

func resolveUndoPatchPaths(app target.App) (target.PatchRecord, bool, string, string, string) {
	if rec, ok := target.LoadPatches()[app.ID]; ok {
		return rec, true, rec.TargetPath, rec.BackupPath, rec.BootFilePath
	}
	if app.AsarPath != "" {
		return target.PatchRecord{}, false, app.AsarPath, app.AsarPath + ".orig.bak", ""
	}
	if app.HasUnpackedApp {
		pkg := filepath.Join(app.ResourcesDir, "app", "package.json")
		return target.PatchRecord{}, false, pkg, pkg + ".orig.bak", filepath.Join(app.ResourcesDir, "app", asarBootName)
	}
	return target.PatchRecord{}, false, "", "", ""
}

func patchAsarFile(appID, asarPath, scriptPath, bundle string) (target.PatchRecord, error) {
	backupPath := asarPath + ".orig.bak"
	origSHA, err := ensureOrigBackup(appID, asarPath, backupPath)
	if err != nil {
		return target.PatchRecord{}, err
	}

	hdr, dataBase, bakSize, pkgBytes, err := parseAsarLayout(backupPath)
	if err != nil {
		return target.PatchRecord{}, err
	}
	origMain, newPkgBytes, isESM, err := rewritePackageJSON(pkgBytes)
	if err != nil {
		return target.PatchRecord{}, err
	}

	bootBytes := buildAsarBootJS(origMain, bundle, isESM)
	oldDataLen := bakSize - dataBase

	bootEntry, err := makeAsarFileEntry(bootBytes, oldDataLen)
	if err != nil {
		return target.PatchRecord{}, err
	}
	pkgEntry, err := makeAsarFileEntry(newPkgBytes, oldDataLen+int64(len(bootBytes)))
	if err != nil {
		return target.PatchRecord{}, err
	}
	hdr.Files[asarBootName] = bootEntry
	hdr.Files["package.json"] = pkgEntry

	framedHeader, err := encodeAsarPickle(hdr)
	if err != nil {
		return target.PatchRecord{}, err
	}

	tmpPath := asarPath + ".voodoo.tmp"
	outFile, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return target.PatchRecord{}, err
	}
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = outFile.Close()
			_ = os.Remove(tmpPath)
		}
	}()

	bakFile, err := os.Open(backupPath)
	if err != nil {
		return target.PatchRecord{}, err
	}
	defer bakFile.Close()
	if _, err := bakFile.Seek(dataBase, io.SeekStart); err != nil {
		return target.PatchRecord{}, err
	}

	hasher := sha256.New()
	mw := io.MultiWriter(outFile, hasher)

	if _, err := mw.Write(framedHeader); err != nil {
		return target.PatchRecord{}, err
	}
	if _, err := io.CopyBuffer(mw, io.LimitReader(bakFile, oldDataLen), make([]byte, 256*1024)); err != nil {
		return target.PatchRecord{}, err
	}
	if _, err := mw.Write(bootBytes); err != nil {
		return target.PatchRecord{}, err
	}
	if _, err := mw.Write(newPkgBytes); err != nil {
		return target.PatchRecord{}, err
	}
	if err := outFile.Sync(); err != nil {
		return target.PatchRecord{}, err
	}
	if err := outFile.Close(); err != nil {
		return target.PatchRecord{}, err
	}
	if err := os.Rename(tmpPath, asarPath); err != nil {
		return target.PatchRecord{}, err
	}
	cleanupTmp = false

	return target.PatchRecord{
		AppID:         appID,
		TargetPath:    asarPath,
		BackupPath:    backupPath,
		OrigSHA256:    origSHA,
		PatchedSHA256: hex.EncodeToString(hasher.Sum(nil)),
		ScriptPath:    scriptPath,
	}, nil
}

func encodeAsarPickle(hdr asarHeader) ([]byte, error) {
	hdrJSON, err := json.Marshal(hdr)
	if err != nil {
		return nil, err
	}
	strLen := uint32(len(hdrJSON))
	aligned := (strLen + 3) & ^uint32(3)
	p2 := 4 + aligned
	p1 := 4 + p2

	out := make([]byte, 16+int(aligned))
	binary.LittleEndian.PutUint32(out[0:4], 4)
	binary.LittleEndian.PutUint32(out[4:8], p1)
	binary.LittleEndian.PutUint32(out[8:12], p2)
	binary.LittleEndian.PutUint32(out[12:16], strLen)
	copy(out[16:], hdrJSON)
	return out, nil
}

func patchUnpackedApp(appID, pkgPath, scriptPath, bundle string) (target.PatchRecord, error) {
	backupPath := pkgPath + ".orig.bak"
	origSHA, err := ensureOrigBackup(appID, pkgPath, backupPath)
	if err != nil {
		return target.PatchRecord{}, err
	}
	pkgBytes, err := os.ReadFile(backupPath)
	if err != nil {
		return target.PatchRecord{}, err
	}
	origMain, newPkgBytes, isESM, err := rewritePackageJSON(pkgBytes)
	if err != nil {
		return target.PatchRecord{}, err
	}
	bootPath := filepath.Join(filepath.Dir(pkgPath), asarBootName)
	bootBytes := buildAsarBootJS(origMain, bundle, isESM)
	if err := atomicWriteSync(bootPath, bootBytes, 0o644); err != nil {
		return target.PatchRecord{}, err
	}
	if err := atomicWriteSync(pkgPath, newPkgBytes, 0o644); err != nil {
		return target.PatchRecord{}, err
	}
	return target.PatchRecord{
		AppID:         appID,
		TargetPath:    pkgPath,
		BackupPath:    backupPath,
		BootFilePath:  bootPath,
		OrigSHA256:    origSHA,
		PatchedSHA256: cdp.SHA256(newPkgBytes),
		ScriptPath:    scriptPath,
	}, nil
}

func ensureOrigBackup(appID, targetPath, backupPath string) (string, error) {
	if _, err := os.Stat(backupPath); err == nil {
		bakSHA, err := fileSHA256(backupPath)
		if err != nil {
			return "", err
		}
		if rec, ok := target.LoadPatches()[appID]; ok && rec.BackupPath == backupPath && rec.OrigSHA256 != "" && bakSHA != rec.OrigSHA256 {
			return "", fmt.Errorf("existing backup %s SHA-256 mismatch (got %s, want %s)", backupPath, bakSHA, rec.OrigSHA256)
		}
		return bakSHA, nil
	}

	origSHA, err := fileSHA256(targetPath)
	if err != nil {
		return "", err
	}
	tmpBak := backupPath + ".tmp"
	if err := copyFileVerified(targetPath, tmpBak, origSHA); err != nil {
		_ = os.Remove(tmpBak)
		return "", err
	}
	if err := os.Rename(tmpBak, backupPath); err != nil {
		_ = os.Remove(tmpBak)
		return "", err
	}
	return origSHA, nil
}

func parseAsarLayout(asarPath string) (asarHeader, int64, int64, []byte, error) {
	f, err := os.Open(asarPath)
	if err != nil {
		return asarHeader{}, 0, 0, nil, err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return asarHeader{}, 0, 0, nil, err
	}
	fileSize := st.Size()

	var hdr [16]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return asarHeader{}, 0, 0, nil, err
	}
	p0 := binary.LittleEndian.Uint32(hdr[0:4])
	p1 := binary.LittleEndian.Uint32(hdr[4:8])
	p2 := binary.LittleEndian.Uint32(hdr[8:12])
	strLen := binary.LittleEndian.Uint32(hdr[12:16])
	dataBase := int64(8) + int64(p1)
	if p0 != 4 || p1 < 8 || p2 < 4 || strLen == 0 || strLen > 16<<20 || int64(16)+int64(strLen) > dataBase || dataBase > fileSize {
		return asarHeader{}, 0, 0, nil, fmt.Errorf("corrupt ASAR Pickle header (p0=%d p1=%d p2=%d strLen=%d)", p0, p1, p2, strLen)
	}

	jsonBuf := make([]byte, strLen)
	if _, err := io.ReadFull(f, jsonBuf); err != nil {
		return asarHeader{}, 0, 0, nil, err
	}

	var parsed asarHeader
	if err := json.Unmarshal(jsonBuf, &parsed); err != nil || parsed.Files == nil {
		return asarHeader{}, 0, 0, nil, errors.New("corrupt ASAR JSON directory")
	}

	rawPkg, ok := parsed.Files["package.json"]
	if !ok {
		return asarHeader{}, 0, 0, nil, errors.New("ASAR archive missing root package.json")
	}
	var pkgMeta asarFileEntry
	if err := json.Unmarshal(rawPkg, &pkgMeta); err != nil {
		return asarHeader{}, 0, 0, nil, err
	}
	off, err := strconv.ParseInt(pkgMeta.Offset, 10, 64)
	if err != nil || off < 0 || pkgMeta.Size <= 0 || dataBase+off+int64(pkgMeta.Size) > fileSize {
		return asarHeader{}, 0, 0, nil, errors.New("invalid package.json offset/size in ASAR")
	}
	pkgBuf := make([]byte, pkgMeta.Size)
	if _, err := f.ReadAt(pkgBuf, dataBase+off); err != nil {
		return asarHeader{}, 0, 0, nil, err
	}
	return parsed, dataBase, fileSize, pkgBuf, nil
}

func rewritePackageJSON(pkgBytes []byte) (string, []byte, bool, error) {
	pkgMap := map[string]any{}
	if err := json.Unmarshal(pkgBytes, &pkgMap); err != nil {
		return "", nil, false, fmt.Errorf("parse package.json: %w", err)
	}
	origMain, _ := pkgMap["main"].(string)
	if origMain == "" {
		origMain = "index.js"
	}
	if origMain == asarBootName {
		return "", nil, false, errors.New("package.json already points to __voodoo_boot.js without a clean backup")
	}
	typ, _ := pkgMap["type"].(string)
	isESM := strings.EqualFold(typ, "module")
	pkgMap["main"] = asarBootName
	out, err := json.MarshalIndent(pkgMap, "", "  ")
	if err != nil {
		return "", nil, false, err
	}
	return origMain, out, isESM, nil
}

func buildAsarBootJS(origMain, bundle string, isESM bool) []byte {
	bundleJSON, _ := json.Marshal(bundle)
	origJSON, _ := json.Marshal(origMain)

	hookSnippet := fmt.Sprintf(`const __voodooBundle = %s;
function __voodooShouldSkip(rawUrl) {
  if (!rawUrl || rawUrl === "about:blank") return true;
  const u = String(rawUrl).toLowerCase();
  if (u.startsWith("devtools://") || u.startsWith("chrome-devtools://") || u.startsWith("chrome://") || u.startsWith("chrome-extension://") || u.startsWith("edge://") || u.startsWith("about:")) return true;
  const clean = u.split(/[?#]/)[0].replace(/\\/g, "/");
  return clean.includes("/splash/") || clean.includes("/splash.html") || clean.includes("/splashscreen") || clean.includes("/updater.html");
}
app.on("web-contents-created", function (_, wc) {
  wc.on("dom-ready", function () {
    if (__voodooShouldSkip(wc.getURL())) return;
    wc.executeJavaScript(__voodooBundle, true).catch(function () {});
  });
});
`, string(bundleJSON))

	if isESM {
		return []byte(fmt.Sprintf(`import { app } from "electron";
import path from "node:path";
import { fileURLToPath, pathToFileURL } from "node:url";
%sconst __voodooDir = path.dirname(fileURLToPath(import.meta.url));
await import(pathToFileURL(path.resolve(__voodooDir, %s)).href);
`, hookSnippet, string(origJSON)))
	}

	return []byte(fmt.Sprintf(`(function () {
const { app } = require("electron");
const path = require("node:path");
const Module = require("node:module");
%sModule._load(path.resolve(__dirname, %s), null, true);
})();
`, hookSnippet, string(origJSON)))
}

func makeAsarFileEntry(data []byte, offset int64) (json.RawMessage, error) {
	fullHash := cdp.SHA256(data)
	var blocks []string
	if len(data) == 0 {
		blocks = []string{fullHash}
	} else {
		for off := 0; off < len(data); off += asarBlockSize {
			end := min(off+asarBlockSize, len(data))
			blocks = append(blocks, cdp.SHA256(data[off:end]))
		}
	}
	return json.Marshal(asarFileEntry{
		Size:   len(data),
		Offset: strconv.FormatInt(offset, 10),
		Integrity: &asarIntegrity{
			Algorithm: "SHA256",
			Hash:      fullHash,
			BlockSize: asarBlockSize,
			Blocks:    blocks,
		},
	})
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.CopyBuffer(h, f, make([]byte, 256*1024)); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func copyFileVerified(srcPath, dstPath, wantSHA string) error {
	src, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer src.Close()

	dst, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644)
	if err != nil {
		return err
	}
	closed := false
	defer func() {
		if !closed {
			_ = dst.Close()
		}
	}()

	h := sha256.New()
	if _, err := io.CopyBuffer(io.MultiWriter(dst, h), src, make([]byte, 256*1024)); err != nil {
		return err
	}
	if err := dst.Sync(); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); got != wantSHA {
		return fmt.Errorf("SHA-256 verification failed copying %s (got %s, want %s)", srcPath, got, wantSHA)
	}
	closed = true
	return dst.Close()
}

func atomicWriteSync(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".voodoo.tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return os.Rename(tmp, path)
}
