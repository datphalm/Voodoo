package pkgmgr

import (
	"context"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strconv"
	"strings"

	"voodoo/internal/runtime"
)

func Pull(ctx context.Context, ref PackageRef, opts PullOptions) (VerifyReport, error) {
	return pull(ctx, ref, opts, nil)
}

func pull(ctx context.Context, ref PackageRef, opts PullOptions, transport http.RoundTripper) (VerifyReport, error) {
	var report VerifyReport
	if err := ctx.Err(); err != nil {
		return report, err
	}
	dest, err := destination(opts.Dest)
	if err != nil {
		return report, err
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), tempPrefix)
	if err != nil {
		return report, err
	}
	defer os.RemoveAll(tmp)
	var receipt Receipt
	if opts.BeforeStage != nil || opts.BeforeInstall != nil {
		id, err := identity(tmp)
		if err != nil {
			return report, err
		}
		receipt = Receipt{Path: dest, Stage: filepath.Base(tmp), Identity: id}
	}
	if opts.BeforeStage != nil {
		if opts.BeforeInstall == nil || opts.Abort == nil {
			return report, errors.New("incomplete staging journal")
		}
		if err := opts.BeforeStage(receipt); err != nil {
			return report, err
		}
	}
	report, digest, err := stage(ctx, ref, tmp, transport, true)
	if err == nil && opts.BeforeInstall != nil {
		receipt.SHA256 = digest
		err = opts.BeforeInstall(receipt)
	}
	if err != nil {
		if opts.BeforeStage != nil {
			err = errors.Join(err, opts.Abort())
		}
		return report, err
	}
	if err = ctx.Err(); err == nil {
		err = os.Rename(tmp, dest)
	}
	if err != nil && opts.BeforeInstall != nil && opts.Abort != nil {
		err = errors.Join(err, opts.Abort())
	}
	return report, err
}

var ErrChanged = errors.New("package has changed since installation; refusing removal")

// Renaming a verified tree to its private tombstone commits the deletion.
// After a crash midway through RemoveAll the original lock may already be gone.
func Undo(ctx context.Context, r Receipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	suffix, ok := strings.CutPrefix(r.Stage, tempPrefix)
	_, numberErr := strconv.ParseUint(suffix, 10, 32)
	if !filepath.IsAbs(r.Path) || !local(r.Path) || filepath.Clean(r.Path) != r.Path || !portable(filepath.Base(r.Path)) ||
		!ok || numberErr != nil || strings.EqualFold(filepath.Base(r.Path), r.Stage) || strings.EqualFold(filepath.Base(r.Path), r.Stage+".deleting") ||
		r.Identity == "" || r.SHA256 != "" && len(r.SHA256) != 64 {
		return errors.New("invalid package receipt")
	}
	parent := filepath.Dir(r.Path)
	tmp := filepath.Join(parent, r.Stage)
	// An interrupted extraction has no final digest. Only the private,
	// identity-matched staging directory may be removed in that state.
	if r.SHA256 == "" {
		st, err := os.Lstat(tmp)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return ErrChanged
		}
		id, err := identity(tmp)
		if err != nil || id != r.Identity {
			return errors.Join(ErrChanged, err)
		}
		return os.RemoveAll(tmp)
	}
	tomb := tmp + ".deleting"
	name := tomb
	st, err := os.Lstat(name)
	for _, candidate := range []string{tmp, r.Path} {
		if !errors.Is(err, fs.ErrNotExist) {
			break
		}
		name = candidate
		st, err = os.Lstat(name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return ErrChanged
	}
	id, err := identity(name)
	if err != nil || id != r.Identity {
		return errors.Join(ErrChanged, err)
	}
	if name == tomb {
		return os.RemoveAll(tomb)
	}
	if err := verifyForUndo(ctx, name, r); err != nil {
		return err
	}
	if err := moveForUndo(ctx, name, tomb, r); err != nil {
		return err
	}
	moved, err := identity(tomb)
	if err != nil || id != moved {
		// The Windows handle-based move can only have moved our verified
		// directory. A different tombstone must not be moved back in its place.
		if goruntime.GOOS == "windows" {
			return errors.Join(ErrChanged, err)
		}
		return errors.Join(ErrChanged, err, os.Rename(tomb, name))
	}
	return os.RemoveAll(tomb)
}

func verifyForUndo(ctx context.Context, name string, r Receipt) error {
	digest, err := treeDigest(ctx, name)
	if err != nil || digest != r.SHA256 {
		return errors.Join(ErrChanged, err)
	}
	if err := runtime.VerifyLock(name); err != nil {
		return errors.Join(ErrChanged, err)
	}
	return ctx.Err()
}
