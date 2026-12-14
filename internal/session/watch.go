package session

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"voodoo/internal/cdp"
	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/target"
	"voodoo/internal/watch"
)

func (h *host) watching(key, id string) bool {
	s := h.watches[key]
	return s != nil && slices.ContainsFunc(s.State().Rule.Mods, func(m watch.Mod) bool { return m.ID == id })
}

// The supervisor serializes effects. Its callbacks acquire the host lock,
// so stop and removal must never wait while holding that lock.
func (h *host) stopWatch(key string) error {
	s := h.watches[key]
	if s == nil {
		return nil
	}
	h.mu.Unlock()
	err := s.Stop()
	h.mu.Lock()
	if h.watches[key] == s {
		delete(h.watches, key)
	}
	return err
}

func (h *host) removeWatched(ctx context.Context, key, id string) error {
	s := h.watches[key]
	if s == nil {
		return errors.New("no active watch")
	}
	h.mu.Unlock()
	err := s.Remove(ctx, id)
	h.mu.Lock()
	if h.watches[key] == s && len(s.State().Rule.Mods) == 0 {
		return errors.Join(err, h.stopWatch(key))
	}
	return err
}

func (h *host) watchCommand(ctx context.Context, op string, r Request) (any, error) {
	key := r.Target
	switch op {
	case "watch.status":
		out := make([]watch.WatchState, 0, len(h.watches))
		for _, k := range slices.Sorted(maps.Keys(h.watches)) {
			if key == "" || key == k {
				out = append(out, h.watches[k].State())
			}
		}
		return out, nil
	case "watch.stop":
		return true, h.stopWatch(key)
	case "watch.remove":
		return true, h.removeWatched(ctx, key, r.Name)
	}
	if h.watches[key] != nil || len(h.watches) >= 32 {
		return nil, errors.New("watch already exists or limit reached")
	}
	base, ok := target.LoadSessions()[key]
	if !ok || base.PID <= 0 || base.ExePath == "" {
		return nil, errors.New("attach the target once before starting a watch")
	}
	var rule watch.WatchRule
	if err := json.Unmarshal(r.Config, &rule); err != nil {
		return nil, err
	}
	rule.Target = key
	if r.Tab != "" {
		rule.Tab = r.Tab
	}
	if len(rule.Mods) > 64 {
		return nil, errors.New("too many watch entries")
	}
	for i, m := range rule.Mods {
		if !filepath.IsAbs(m.Path) {
			return nil, errors.New("watch needs absolute local package paths")
		}
		pkg, err := modpkg.Load(ctx, m.Path, nil)
		if err != nil {
			return nil, err
		}
		meta := pkg.Manifest.Mod
		if !pkg.Manifest.MatchesApp(target.App{ID: base.AppID, Name: base.AppID}) {
			return nil, fmt.Errorf("%s does not target %s", meta.ID, base.AppID)
		}
		if w := h.work[key]; w != nil && w.packages[meta.ID] != nil {
			return nil, fmt.Errorf("mod %s already installed", meta.ID)
		}
		locked := m.Locked || pkg.Manifest.Lock != nil && pkg.Manifest.Lock.Required
		if err := pkg.Validate(locked); err != nil {
			return nil, err
		}
		rule.Mods[i] = watch.Mod{ID: meta.ID, Path: pkg.Dir, Priority: meta.Priority, Locked: locked}
	}
	claim := rand.Text()
	wal := journal.Default()
	if err := wal.Claim(ctx, journal.ResourceClaim{ID: claim, Kind: "watch", Target: key, PID: os.Getpid()}); err != nil {
		return nil, err
	}
	var current target.Session
	var generation uint64
	var instance string
	owned := make(map[string]*installedPackage)
	supervisor := watch.ReattachSupervisor{
		Probe: func(ctx context.Context, rule watch.WatchRule) (string, error) {
			h.mu.Lock()
			live := h.work[key]
			if live != nil && live.managed != nil && len(owned) > 0 {
				select {
				case <-live.managed.Done():
				default:
					h.mu.Unlock()
					return instance, nil
				}
			}
			h.mu.Unlock()
			next, err := cdp.Reconnect(ctx, base, rule.PID, rule.Port, rule.Tab)
			if err != nil || next.PID == 0 {
				return "", err
			}
			if len(owned) > 0 {
				generation++
			}
			current = next
			instance = fmt.Sprintf("%s/%d", cdp.SHA256([]byte(current.BrowserWSURL+current.TabID)), generation)
			return instance, nil
		},
		Apply: func(ctx context.Context, rule watch.WatchRule, m watch.Mod) error {
			pkg, err := modpkg.Load(ctx, m.Path, nil)
			if err != nil {
				return err
			}
			if pkg.Manifest.Mod.ID != m.ID || pkg.Manifest.Mod.Priority != m.Priority {
				return errors.New("watched package identity or priority changed")
			}
			h.mu.Lock()
			defer h.mu.Unlock()
			if h.closed || h.clearing || ctx.Err() != nil {
				return context.Canceled
			}
			if old := h.work[key]; old != nil && old.session.BrowserWSURL != current.BrowserWSURL {
				if _, err = h.release(old); err != nil {
					return err
				}
			}
			w, err := h.workspace(key)
			if err != nil {
				return err
			}
			if w.session.BrowserWSURL != current.BrowserWSURL || w.packages[m.ID] != nil {
				return errors.New("watch target or stack changed")
			}
			rec := modpkg.AppliedRecord(base.AppID, base.Isolated, target.ModeCDP, pkg)
			_, err = w.apply(ctx, cdp.InstallRequest{Record: rec, Locked: m.Locked, Tab: current.TabID, Browser: ruleBrowser(base)})
			if err == nil {
				owned[m.ID] = w.packages[m.ID]
				return nil
			}
			if w.packages[m.ID] != nil {
				err = errors.Join(err, w.remove(context.WithoutCancel(ctx), m.ID))
			}
			if w.managed != nil && len(w.packages) == 0 {
				_, closeErr := w.managed.Close()
				err = errors.Join(err, closeErr)
				w.managed = nil
				err = errors.Join(err, w.unpinPage())
			}
			return err
		},
		Undo: func(ctx context.Context, rule watch.WatchRule, m watch.Mod) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			if w := h.work[key]; w != nil && owned[m.ID] != nil && w.packages[m.ID] == owned[m.ID] {
				if err := w.remove(ctx, m.ID); err != nil {
					return err
				}
			}
			delete(owned, m.ID)
			return nil
		},
		Notify: func(e watch.WatchEvent) {
			h.enqueue(busMessage{target: key, event: graph.Event{Topic: "watch." + e.State.Status, Data: raw(e.State.Generation)}})
		},
	}
	s, err := supervisor.Start(h.ctx, rule)
	if err != nil {
		return nil, errors.Join(err, wal.Release(context.Background(), claim))
	}
	h.watches[key] = s
	h.wg.Go(func() {
		<-s.Done()
		if err := wal.Release(context.Background(), claim); err != nil {
			h.enqueue(busMessage{target: key, event: graph.Event{Topic: "watch.error", Data: raw(err.Error())}})
		}
	})
	return s.State(), nil
}

func ruleBrowser(s target.Session) bool {
	switch s.AppID {
	case "chrome", "chromium", "edge", "brave":
		return true
	}
	return s.AppID == fmt.Sprintf("cef-%d", s.PID) || s.AppID == fmt.Sprintf("webview2-%d", s.PID)
}
