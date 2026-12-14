package pkgmgr

import (
	"context"
	"errors"
	"fmt"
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
	return publish(ctx, dest, opts, func(tmp string) (VerifyReport, string, error) {
		return stage(ctx, ref, tmp, transport, true)
	})
}

// prepare returns the tree digest separately because a pulled archive's
// report contains the archive digest, which cannot verify an extracted tree.
func publish(ctx context.Context, dest string, opts PullOptions, prepare func(string) (VerifyReport, string, error)) (report VerifyReport, err error) {
	if opts.BeforeStage != nil && (opts.BeforeInstall == nil || opts.Abort == nil) {
		return report, errors.New("incomplete staging journal")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), tempPrefix)
	if err != nil {
		return report, err
	}
	id, err := identity(tmp)
	if err != nil {
		return report, fmt.Errorf("cannot identify package stage %q: %w", tmp, err)
	}
	r := Receipt{Path: dest, Stage: filepath.Base(tmp), Identity: id}
	var abort func() error
	defer func() {
		// Never touch the old name after a successful move. On failure keep
		// the claim live until the stage is gone, even after cancellation.
		if err == nil {
			return
		}
		if cleanup := discardStage(context.WithoutCancel(ctx), tmp, r); cleanup != nil {
			err = errors.Join(err, fmt.Errorf("package stage cleanup incomplete for %q: %w", tmp, cleanup))
		} else if abort != nil {
			err = errors.Join(err, abort())
		}
	}()
	if opts.BeforeStage != nil {
		if err := opts.BeforeStage(r); err != nil {
			return report, err
		}
		abort = opts.Abort
		if err := checkDirectory(tmp, id); err != nil {
			return report, err
		}
	}
	report, r.SHA256, err = prepare(tmp)
	if err != nil {
		return report, err
	}
	if opts.BeforeInstall != nil {
		if err := opts.BeforeInstall(r); err != nil {
			return report, err
		}
		abort = opts.Abort
		if err := verifyPackage(ctx, tmp, r); err != nil {
			return report, err
		}
	}
	if err := ctx.Err(); err != nil {
		return report, err
	}
	return report, movePackage(ctx, tmp, dest, r)
}

func discardStage(ctx context.Context, tmp string, r Receipt) error {
	if r.SHA256 == "" {
		if err := checkDirectory(tmp, r.Identity); err != nil {
			return err
		}
		return os.RemoveAll(tmp)
	}
	// A complete receipt requires an intact tree. Commit deletion by moving
	// only the stage to its private tombstone so Undo can resume a partial
	// removal. Never fall back to the destination after a failed publication.
	return removePackage(ctx, tmp, tmp+".deleting", r)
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
		err := discardStage(ctx, tmp, r)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	}
	tomb := tmp + ".deleting"
	name := tomb
	_, err := os.Lstat(name)
	for _, candidate := range []string{tmp, r.Path} {
		if !errors.Is(err, fs.ErrNotExist) {
			break
		}
		name = candidate
		_, err = os.Lstat(name)
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if name == tomb {
		if err := checkDirectory(tomb, r.Identity); err != nil {
			return err
		}
		return os.RemoveAll(tomb)
	}
	return removePackage(ctx, name, tomb, r)
}

func removePackage(ctx context.Context, name, tomb string, r Receipt) error {
	if err := verifyPackage(ctx, name, r); err != nil {
		return err
	}
	if err := movePackage(ctx, name, tomb, r); err != nil {
		return err
	}
	moved, err := identity(tomb)
	if err != nil || r.Identity != moved {
		// The Windows handle-based move can only have moved our verified
		// directory. A different tombstone must not be moved back in its place.
		if goruntime.GOOS == "windows" {
			return errors.Join(ErrChanged, err)
		}
		return errors.Join(ErrChanged, err, os.Rename(tomb, name))
	}
	return os.RemoveAll(tomb)
}

func checkDirectory(name, expected string) error {
	st, err := os.Lstat(name)
	if err != nil || !st.IsDir() {
		return errors.Join(ErrChanged, err)
	}
	id, err := identity(name)
	if err != nil || id != expected {
		return errors.Join(ErrChanged, err)
	}
	return nil
}

func verifyPackage(ctx context.Context, name string, r Receipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := checkDirectory(name, r.Identity); err != nil {
		return err
	}
	digest, err := treeDigest(ctx, name)
	if err != nil || digest != r.SHA256 {
		return errors.Join(ErrChanged, err)
	}
	if err := runtime.VerifyLock(name); err != nil {
		return errors.Join(ErrChanged, err)
	}
	return ctx.Err()
}
