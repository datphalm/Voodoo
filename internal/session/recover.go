package session

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"voodoo/internal/cdp"
	"voodoo/internal/drivers/android"
	"voodoo/internal/drivers/audio"
	"voodoo/internal/drivers/fsclip"
	"voodoo/internal/electron"
	"voodoo/internal/journal"
	"voodoo/internal/pkgmgr"
	"voodoo/internal/shader"
	"voodoo/internal/sidecar"
	"voodoo/internal/trace"
	"voodoo/internal/uia"
)

func Pull(ctx context.Context, ref pkgmgr.PackageRef, dest string) (pkgmgr.VerifyReport, error) {
	wal := journal.Default()
	id := rand.Text()
	claim := func(r pkgmgr.Receipt) error {
		return wal.Claim(ctx, journal.ResourceClaim{ID: id, Kind: "package", Receipt: raw(r)})
	}
	return pkgmgr.Pull(ctx, ref, pkgmgr.PullOptions{Dest: dest, BeforeStage: claim, BeforeInstall: claim, Abort: func() error { return wal.Release(context.Background(), id) }})
}

// An HWND or a pipe name is reusable. Only the owning process may close
// native handles. After its death the kernel has already released them.
func restore(ctx context.Context, c journal.ResourceClaim) error {
	switch c.Kind {
	case "asar":
		return electron.RecoverPatch(ctx, c)
	case "android":
		return android.Recover(ctx, c.Receipt)
	case "audio":
		return audio.Recover(ctx, c.Receipt)
	case "fsclip":
		return fsclip.Recover(ctx, c.Receipt)
	case "package":
		var r pkgmgr.Receipt
		if err := json.Unmarshal(c.Receipt, &r); err != nil {
			return err
		}
		return pkgmgr.Undo(ctx, r)
	case "uia":
		var r uia.Receipt
		if err := json.Unmarshal(c.Receipt, &r); err != nil {
			return err
		}
		if r.ID != c.ID {
			return errors.New("UIA receipt mismatch")
		}
		return uia.Recover(ctx, r)
	case "mods", "graph", "trace", "shader":
		return cdp.RecoverPage(ctx, c, func(ctx context.Context, eval func(context.Context, string) (json.RawMessage, error), key string) error {
			if c.Kind == "shader" {
				return shader.Recover(ctx, eval)
			}
			js, err := trace.Uninstall(key)
			if err == nil {
				_, err = eval(ctx, js)
			}
			return err
		})
	case "watch", "layer", "graft", "pipe":
		if c.PID <= 0 {
			return errors.New("invalid native resource owner")
		}
		return nil
	default:
		return fmt.Errorf("unknown recovery resource %q", c.Kind)
	}
}

func Recover(ctx context.Context) (journal.RecoveryReport, error) {
	wal := journal.Default()
	if _, err := os.Stat(filepath.Join(wal.Dir, "journal.jsonl")); errors.Is(err, os.ErrNotExist) {
		return journal.RecoveryReport{}, nil
	}
	lock, err := sidecar.LockStopped()
	if err != nil {
		return journal.RecoveryReport{}, err
	}
	defer lock.Close()
	wal.Restore = restore
	return wal.Recover(ctx)
}

func (w *workspace) track(ctx context.Context, kind string) error {
	if w.claims[kind] != "" {
		return fmt.Errorf("%s already active", kind)
	}
	id := rand.Text()
	if err := journal.Default().Claim(ctx, journal.ResourceClaim{ID: id, Kind: strings.SplitN(kind, "/", 2)[0], Target: w.id, PID: os.Getpid()}); err != nil {
		return err
	}
	w.claims[kind] = id
	return nil
}

func (w *workspace) discharge(kind string) error {
	id := w.claims[kind]
	if id == "" {
		return nil
	}
	if err := journal.Default().Release(context.Background(), id); err != nil {
		return err
	}
	delete(w.claims, kind)
	return nil
}

func undoPackages(ctx context.Context) error {
	wal := journal.Default()
	if _, err := os.Stat(wal.Dir); errors.Is(err, os.ErrNotExist) {
		return nil
	}
	claims, err := wal.Pending(ctx)
	if err != nil {
		return err
	}
	var failures []error
	for i := len(claims) - 1; i >= 0; i-- {
		c := claims[i]
		if c.Kind != "package" {
			continue
		}
		err := restore(ctx, c)
		if err == nil {
			err = wal.Release(ctx, c.ID)
		}
		if err != nil {
			failures = append(failures, err)
		}
	}
	return errors.Join(failures...)
}
