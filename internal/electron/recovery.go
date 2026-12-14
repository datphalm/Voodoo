package electron

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"voodoo/internal/cdp"
	"voodoo/internal/journal"
	"voodoo/internal/target"
)

type patchReceipt struct {
	target.PatchRecord
	Previous, PreviousBoot string
}

func patchID(path string) string { return "asar-" + cdp.SHA256([]byte(filepath.Clean(path))) }

func commitPatch(ctx context.Context, rec target.PatchRecord, replace func() error) error {
	wal := journal.Default()
	lock, err := wal.LockPatches(ctx)
	if err != nil {
		return err
	}
	defer lock.Close()
	r := patchReceipt{PatchRecord: rec, Previous: rec.OrigSHA256}
	if old, ok := target.LoadPatches()[rec.AppID]; ok {
		if old.TargetPath != rec.TargetPath || old.OrigSHA256 != rec.OrigSHA256 {
			return errors.New("different installation already owns this patch ID")
		}
		r.Previous, r.PreviousBoot = old.PatchedSHA256, old.BootSHA256
	}
	if sha, err := fileSHA256(rec.TargetPath); err != nil || sha != r.Previous {
		return fmt.Errorf("refusing to replace changed %s", rec.TargetPath)
	}
	if rec.BootFilePath != "" {
		sha, err := fileSHA256(rec.BootFilePath)
		if !errors.Is(err, os.ErrNotExist) && (err != nil || sha != r.PreviousBoot) {
			return errors.New("unowned or changed boot file")
		}
	}
	data, err := json.Marshal(r)
	if err != nil {
		return err
	}
	id := patchID(rec.TargetPath)
	if err = wal.Claim(ctx, journal.ResourceClaim{ID: id, Kind: "asar", Target: rec.AppID, Receipt: data}); err != nil {
		return err
	}
	if r.Previous == rec.OrigSHA256 {
		err = copyFileVerified(rec.TargetPath, rec.BackupPath, rec.OrigSHA256)
		if errors.Is(err, os.ErrExist) {
			return errors.Join(err, wal.Release(context.WithoutCancel(ctx), id))
		}
	}
	if err == nil {
		err = replace()
	}
	if err == nil {
		err = target.SavePatch(rec)
	}
	if err == nil {
		return nil
	}
	cleanup := context.WithoutCancel(ctx)
	if restoreErr := r.restore(cleanup); restoreErr != nil {
		return errors.Join(err, restoreErr)
	}
	return errors.Join(err, wal.Release(cleanup, id))
}

func decodePatch(c journal.ResourceClaim) (patchReceipt, error) {
	var r patchReceipt
	if c.Kind != "asar" || json.Unmarshal(c.Receipt, &r) != nil || c.Target != r.AppID || c.ID != patchID(r.TargetPath) || r.PatchedSHA256 == "" || r.OrigSHA256 == "" {
		return patchReceipt{}, errors.New("invalid Electron patch receipt")
	}
	return r, nil
}

// The WAL precedes both the installation change and patches.json. If the
// latter is missing or stale after a crash, never learn the expected digest
// from the very backup that we need to authenticate.
func undoReceipt(ctx context.Context, rec target.PatchRecord, recorded bool) (patchReceipt, error) {
	claims, err := journal.Default().Pending(ctx)
	if err != nil {
		return patchReceipt{}, err
	}
	id := patchID(rec.TargetPath)
	for _, c := range claims {
		if c.ID == id {
			if c.Target != rec.AppID {
				return patchReceipt{}, errors.New("patch belongs to a different app")
			}
			return decodePatch(c)
		}
	}
	if !recorded {
		// Legacy installations without a journal still require boot marker
		// validation in restore.
		rec.OrigSHA256, err = fileSHA256(rec.BackupPath)
	}
	return patchReceipt{PatchRecord: rec}, err
}

func RecoverPatch(ctx context.Context, c journal.ResourceClaim) error {
	r, err := decodePatch(c)
	if err != nil {
		return err
	}
	return r.restore(ctx)
}

func (r patchReceipt) restore(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if r.TargetPath == "" || r.BackupPath != r.TargetPath+".orig.bak" || r.BootFilePath != "" && r.BootFilePath != filepath.Join(filepath.Dir(r.TargetPath), asarBootName) {
		return errors.New("invalid patch paths")
	}
	current, err := fileSHA256(r.TargetPath)
	if err != nil {
		return err
	}
	bak, err := fileSHA256(r.BackupPath)
	if err != nil && !(errors.Is(err, os.ErrNotExist) && current == r.OrigSHA256) {
		return err
	}
	if err == nil && bak != r.OrigSHA256 {
		return fmt.Errorf("backup %s SHA-256 mismatch", r.BackupPath)
	}
	if r.BootFilePath != "" {
		sha, err := fileSHA256(r.BootFilePath)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if err == nil && sha != r.BootSHA256 && sha != r.PreviousBoot {
			if r.BootSHA256 != "" {
				return errors.New("boot file changed after patch")
			}
			// Early patch records predate boot file hashes.
			data, err := os.ReadFile(r.BootFilePath)
			if err != nil || !bytes.Contains(data, []byte("const __voodooBundle = ")) {
				return errors.New("unrecognized legacy boot file")
			}
		}
	}
	if current == r.OrigSHA256 && r.PatchedSHA256 == "" {
		return errors.New("unowned backup matches the installation")
	}
	if current != r.OrigSHA256 {
		if r.PatchedSHA256 != "" && current != r.PatchedSHA256 && current != r.Previous {
			return errors.New("installation changed after patch")
		}
		if strings.HasSuffix(strings.ToLower(r.TargetPath), ".asar") {
			if _, _, _, _, err := parseAsarLayout(r.BackupPath); err != nil {
				return fmt.Errorf("backup ASAR header: %w", err)
			}
		}
		if r.PatchedSHA256 == "" {
			// A backup alone is insufficient evidence that this target is ours.
			var pkg []byte
			if r.BootFilePath == "" {
				_, _, _, pkg, err = parseAsarLayout(r.TargetPath)
			} else {
				pkg, err = readPackage(r.TargetPath)
			}
			var entry struct{ Main string }
			if err != nil || json.Unmarshal(pkg, &entry) != nil || entry.Main != asarBootName {
				return errors.New("unrecognized installation backup")
			}
		}
		if err := copyFileVerified(r.BackupPath, r.TargetPath, r.OrigSHA256); err != nil {
			return err
		}
	}
	for _, path := range []string{r.BootFilePath, r.BackupPath} {
		if path != "" {
			if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	if err := syncPatchDir(r.TargetPath); err != nil {
		return err
	}
	if err := target.DeletePatch(r.AppID); err != nil {
		return err
	}
	return target.DeleteAppliedMod(r.AppID, false)
}
