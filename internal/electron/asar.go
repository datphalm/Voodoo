package electron

import (
	"bytes"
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
	"runtime"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/journal"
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
	if err := ctx.Err(); err != nil {
		return nil, err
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
		rec, err = patchAsarFile(ctx, app.ID, targetPath, absScript, bundle)
	} else {
		rec, err = patchUnpackedApp(ctx, app.ID, targetPath, absScript, bundle)
	}
	if err != nil {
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
	rec, recorded := resolvePatch(app)
	if rec.BackupPath != "" {
		_, statErr := os.Lstat(rec.BackupPath)
		if statErr == nil || recorded {
			lock, err := journal.Default().LockPatches(ctx)
			if err != nil {
				return nil, err
			}
			defer lock.Close()
			receipt, err := undoReceipt(ctx, rec, recorded)
			if err != nil {
				return nil, err
			}
			relaunched, err := stopRunningForPatch(app, opts.Relaunch, filepath.Base(rec.TargetPath))
			if err != nil {
				return nil, err
			}
			if err := receipt.restore(ctx); err != nil {
				return nil, err
			}
			if err := journal.Default().Release(ctx, patchID(rec.TargetPath)); err != nil {
				return nil, err
			}
			out.PatchRestored, out.OrigSHA256 = rec.TargetPath, receipt.OrigSHA256
			if relaunched {
				if _, _, err := cdp.Spawn(app.ExePath, nil, nil); err != nil {
					return nil, err
				}
			}
		} else if !errors.Is(statErr, os.ErrNotExist) {
			return nil, statErr
		}
	}

	if out.CDPRestoredPages == 0 && !keeperStopped && out.PatchRestored == "" {
		return nil, fmt.Errorf("no active live injection or .orig.bak patch found for %s", app.ID)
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

func resolvePatch(app target.App) (target.PatchRecord, bool) {
	if rec, ok := target.LoadPatches()[app.ID]; ok {
		return rec, true
	}
	rec := target.PatchRecord{AppID: app.ID, TargetPath: app.AsarPath}
	if rec.TargetPath == "" && app.HasUnpackedApp {
		rec.TargetPath = filepath.Join(app.ResourcesDir, "app", "package.json")
		rec.BootFilePath = filepath.Join(filepath.Dir(rec.TargetPath), asarBootName)
	}
	if rec.TargetPath != "" {
		rec.BackupPath = rec.TargetPath + ".orig.bak"
	}
	return rec, false
}

func patchAsarFile(ctx context.Context, appID, asarPath, scriptPath, bundle string) (target.PatchRecord, error) {
	backupPath := asarPath + ".orig.bak"
	source, origSHA, err := patchSource(appID, asarPath)
	if err != nil {
		return target.PatchRecord{}, err
	}

	hdr, dataBase, bakSize, pkgBytes, err := parseAsarLayout(source)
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

	outFile, err := os.CreateTemp(filepath.Dir(asarPath), ".voodoo-*.tmp")
	if err != nil {
		return target.PatchRecord{}, err
	}
	tmpPath := outFile.Name()
	defer os.Remove(tmpPath)
	defer outFile.Close()

	bakFile, err := os.Open(source)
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
	if _, err := io.CopyN(mw, bakFile, oldDataLen); err != nil {
		return target.PatchRecord{}, err
	}
	if err := bakFile.Close(); err != nil {
		return target.PatchRecord{}, err
	}
	if _, err := mw.Write(bootBytes); err != nil {
		return target.PatchRecord{}, err
	}
	if _, err := mw.Write(newPkgBytes); err != nil {
		return target.PatchRecord{}, err
	}
	if err := syncReplacement(outFile, asarPath); err != nil {
		return target.PatchRecord{}, err
	}
	if err := outFile.Close(); err != nil {
		return target.PatchRecord{}, err
	}
	rec := target.PatchRecord{
		AppID:         appID,
		TargetPath:    asarPath,
		BackupPath:    backupPath,
		OrigSHA256:    origSHA,
		PatchedSHA256: hex.EncodeToString(hasher.Sum(nil)),
		ScriptPath:    scriptPath,
	}
	return rec, commitPatch(ctx, rec, func() error { return publishPatch(tmpPath, asarPath) })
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

func patchUnpackedApp(ctx context.Context, appID, pkgPath, scriptPath, bundle string) (target.PatchRecord, error) {
	backupPath := pkgPath + ".orig.bak"
	source, origSHA, err := patchSource(appID, pkgPath)
	if err != nil {
		return target.PatchRecord{}, err
	}
	pkgBytes, err := readPackage(source)
	if err != nil {
		return target.PatchRecord{}, err
	}
	origMain, newPkgBytes, isESM, err := rewritePackageJSON(pkgBytes)
	if err != nil {
		return target.PatchRecord{}, err
	}
	bootPath := filepath.Join(filepath.Dir(pkgPath), asarBootName)
	bootBytes := buildAsarBootJS(origMain, bundle, isESM)
	rec := target.PatchRecord{
		BootSHA256:    cdp.SHA256(bootBytes),
		AppID:         appID,
		TargetPath:    pkgPath,
		BackupPath:    backupPath,
		BootFilePath:  bootPath,
		OrigSHA256:    origSHA,
		PatchedSHA256: cdp.SHA256(newPkgBytes),
		ScriptPath:    scriptPath,
	}
	return rec, commitPatch(ctx, rec, func() error {
		if err := writeVerified(bootPath, bytes.NewReader(bootBytes), rec.BootSHA256); err != nil {
			return err
		}
		return writeVerified(pkgPath, bytes.NewReader(newPkgBytes), rec.PatchedSHA256)
	})
}

func patchSource(appID, path string) (string, string, error) {
	rec, ok := target.LoadPatches()[appID]
	if ok {
		if rec.TargetPath != path || rec.BackupPath != path+".orig.bak" {
			return "", "", errors.New("different installation already owns this patch ID")
		}
		path = rec.BackupPath
	} else if _, err := os.Lstat(path + ".orig.bak"); !errors.Is(err, os.ErrNotExist) {
		return "", "", errors.New("existing backup without patch record; run undo first")
	}
	sha, err := fileSHA256(path)
	if err == nil && ok && sha != rec.OrigSHA256 {
		return "", "", errors.New("existing backup SHA-256 mismatch")
	}
	return path, sha, err
}

func readPackage(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, 16<<20+1))
	if len(data) > 16<<20 {
		return nil, errors.New("package metadata exceeds 16 MiB")
	}
	return data, err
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
	if p0 != 4 || p1 < 8 || p2 != p1-4 || strLen == 0 || strLen > 16<<20 || p2 != 4+((strLen+3)&^uint32(3)) || int64(16)+int64(strLen) > dataBase || dataBase > fileSize {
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
	if err != nil || off < 0 || pkgMeta.Size <= 0 || pkgMeta.Size > 16<<20 || off > fileSize-dataBase-int64(pkgMeta.Size) {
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
	if pkgMap == nil {
		return "", nil, false, errors.New("package.json must be an object")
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
	st, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	if !st.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", path)
	}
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

	return writeVerified(dstPath, src, wantSHA)
}

func writeVerified(path string, src io.Reader, wantSHA string) error {
	dst, err := os.CreateTemp(filepath.Dir(path), ".voodoo-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(dst.Name())
	defer dst.Close()
	h := sha256.New()
	if _, err = io.Copy(io.MultiWriter(dst, h), src); err != nil {
		return err
	}
	if hex.EncodeToString(h.Sum(nil)) != wantSHA {
		return fmt.Errorf("SHA-256 verification failed copying %s", path)
	}
	if err = syncReplacement(dst, path); err != nil {
		return err
	}
	if err = dst.Close(); err != nil {
		return err
	}
	return publishPatch(dst.Name(), path)
}

// Keep newly created backups and boot files private. A replacement must
// preserve the installed file's permissions instead of making it public.
func syncReplacement(tmp *os.File, path string) error {
	info, err := os.Lstat(path)
	if err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("%s is not a regular file", path)
		}
		if err := tmp.Chmod(info.Mode().Perm()); err != nil {
			return err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return tmp.Sync()
}

func publishPatch(tmp, path string) error {
	if strings.HasSuffix(path, ".orig.bak") {
		// Publish only complete, synced bytes. A competing backup must
		// survive even if it appeared after our initial existence check.
		if err := os.Link(tmp, path); err != nil {
			return err
		}
	} else if err := os.Rename(tmp, path); err != nil {
		return err
	}
	return syncPatchDir(path)
}

// On Unix the directory entry must be durable before replacing the target
// or removing the last backup. Windows does not support directory fsync.
func syncPatchDir(path string) error {
	if runtime.GOOS == "windows" {
		return nil
	}
	dir, err := os.Open(filepath.Dir(path))
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}
