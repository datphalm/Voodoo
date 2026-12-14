package journal

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func processKind(kind string) bool {
	return kind == "driver" || kind == "keeper" || kind == "sidecar"
}

func fileKind(kind string) bool {
	return kind == "temp" || kind == "socket" || kind == "lock"
}

func (s WALStore) TrackSelf(ctx context.Context, kind string) (string, error) {
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		return "", err
	}
	defer p.Release()
	return s.TrackProcess(ctx, kind, p)
}

// TrackProcess accepts only this process or a direct child. A bare PID is
// insufficient as it may have been recycled before the next recovery.
func (s WALStore) TrackProcess(ctx context.Context, kind string, p *os.Process) (string, error) {
	if !processKind(kind) || p == nil || p.Pid <= 1 {
		return "", errors.New("journal: invalid process claim")
	}
	stamp, err := processIdentity(p, p.Pid != os.Getpid())
	if err != nil {
		return "", err
	}
	c := ResourceClaim{ID: rand.Text(), Kind: kind, PID: p.Pid, Identity: stamp}
	if err := s.append(ctx, Claim, c); err != nil {
		return "", err
	}
	return c.ID, nil
}

func stopProcess(ctx context.Context, c ResourceClaim) error {
	if c.PID <= 1 || c.PID == os.Getpid() || c.Identity == "" {
		return errors.New("journal: refusing unsafe process cleanup")
	}
	p, err := os.FindProcess(c.PID)
	if err != nil {
		if gone(err) {
			return nil
		}
		return err
	}
	defer p.Release()
	stamp, err := processIdentity(p, false)
	if err != nil {
		if gone(err) {
			return nil
		}
		return err
	}
	if stamp != c.Identity {
		return nil
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = p.Kill(); err != nil && !gone(err) {
		if _, check := processIdentity(p, false); !gone(check) {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for delay := time.Millisecond; ; delay = min(delay*2, 50*time.Millisecond) {
		stamp, err := processIdentity(p, false)
		if gone(err) || err == nil && stamp != c.Identity {
			return nil
		}
		if err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
	}
}

func fileStamp(root *os.Root, kind, name string) (string, error) {
	if !filepath.IsLocal(name) || name != filepath.Base(name) || strings.ContainsAny(name, ":/\\~") ||
		strings.HasPrefix(strings.ToLower(name), "journal.") || strings.TrimRight(name, ". ") != name {
		return "", errors.New("journal: expected an owned file directly under the journal directory")
	}
	info, err := root.Lstat(name)
	if err != nil {
		return "", err
	}
	if kind == "socket" && info.Mode().Type() != os.ModeSocket || kind != "socket" && !info.Mode().IsRegular() {
		return "", fmt.Errorf("journal: unexpected file type for %q", name)
	}
	return fileIdentity(root, name, info)
}

func (s WALStore) TrackFile(ctx context.Context, kind, path string) (string, error) {
	if !fileKind(kind) {
		return "", errors.New("journal: invalid file claim")
	}
	cleanPath := filepath.Clean(path)
	name, err := filepath.Rel(s.Dir, cleanPath)
	if err != nil {
		return "", err
	}
	if name != filepath.Base(name) {
		if realDir, err1 := filepath.EvalSymlinks(s.Dir); err1 == nil {
			if realParent, err2 := filepath.EvalSymlinks(filepath.Dir(cleanPath)); err2 == nil && realDir == realParent {
				name = filepath.Base(cleanPath)
			}
		}
	}
	l, err := s.open(ctx)
	if err != nil {
		return "", err
	}
	defer l.close()
	stamp, err := fileStamp(l.root, kind, name)
	if err != nil {
		return "", err
	}
	c := ResourceClaim{ID: rand.Text(), Kind: kind, Path: name, Identity: stamp}
	if err := l.append(ctx, WALEntry{time.Now().UTC(), Claim, c}); err != nil {
		return "", err
	}
	return c.ID, nil
}

func (l *ledger) removeFile(c ResourceClaim) error {
	stamp, err := fileStamp(l.root, c.Kind, c.Path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if stamp != c.Identity {
		return errors.New("journal: owned file has been replaced")
	}
	if err = l.root.Remove(c.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return l.syncMetadata()
}
