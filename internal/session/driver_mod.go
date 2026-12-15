package session

import (
	"context"
	"crypto/rand"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"voodoo/internal/graph"
	"voodoo/internal/journal"
	"voodoo/internal/modpkg"
	"voodoo/internal/runtime"
	"voodoo/internal/vdp"
)

var errDriverHandle = errors.New("no active driver installation for this rollback handle")

// IsUndoHandle reserves a CLI namespace. Even an expired or malformed handle
// must never fall through to app discovery or an unrelated package by name.
func IsUndoHandle(s string) bool { return strings.HasPrefix(s, "undo_") }

func isNativeCommand(path string) bool {
	return filepath.IsAbs(path) && filepath.Base(path) == "voodoo-driver-native.exe"
}

// The provider's receipt stays inside the runtime undo closure. A new client
// using the same provider name cannot inherit the previous client's handle.
type driverMod struct {
	id, provider, backend string
	client                *vdp.Client
}

func (w *workspace) installLocalDriver(ctx context.Context, m runtime.Manifest, d runtime.DriverSpec, a graph.Action) (any, error) {
	if w.id != "local" || w.mods.Len() >= 64 || len(w.vdp) >= 16 {
		return nil, errors.New("local driver workspace unavailable or full")
	}
	backend, err := modpkg.LocalDriverBackend(d)
	if err != nil {
		return nil, err
	}
	if w.vdp[d.Name] != nil || w.driverWatched(d.Name) {
		return nil, errors.New("driver already connected or reserved by branch history")
	}
	if err := w.mods.Preflight(m); err != nil {
		return nil, err
	}
	handle := "undo_" + rand.Text()
	mod := &driverMod{id: m.Mod.ID, provider: d.Name, backend: backend}
	// Bind the validated single apply rule as one exclusive hook. This keeps
	// provider registration, mutation and retryable undo on the same stack
	// without also starting an unregistered client from the manifest command.
	hook := runtime.Hook{
		Capability: "vdp", Target: "driver/" + d.Name, Exclusive: true,
		Install: func(setup context.Context) (runtime.Undo, error) {
			return w.startLocalDriver(setup, mod, handle, d.Args, a)
		},
	}
	m.Drivers, m.Rules = nil, nil
	if err := w.installRules(ctx, m, hook); err != nil {
		return nil, err
	}
	return map[string]any{"mod": m.Mod, "target": w.id, "managed": true,
		"provider": d.Name, "backend": backend, "handle": handle}, nil
}

func (w *workspace) startLocalDriver(ctx context.Context, mod *driverMod, handle string, args []string, a graph.Action) (runtime.Undo, error) {
	path, release, err := trustedDriver(mod.provider, mod.backend)
	if err != nil {
		return nil, err
	}
	defer release()
	c, err := vdp.StartOwned(ctx, journal.Default(), path, args...)
	if err != nil {
		return nil, err
	}
	if c.ID() != mod.provider {
		return nil, errors.Join(errors.New("driver handshake returned an unexpected provider"), c.Close())
	}
	if err := w.registerDriver(ctx, c, false); err != nil {
		return nil, err
	}
	receipt, err := w.invokeLocalDriver(ctx, mod, a)
	if receipt == "" {
		// Without a receipt there is no inverse to retry. Disconnect waits
		// for the owned process and its WAL release even if EOF arrived
		// before c.Done. A close error must not install a draining hook.
		return nil, errors.Join(err, w.disconnect(mod.provider))
	}
	mod.client = c
	if w.driverMods == nil {
		w.driverMods = make(map[string]*driverMod)
	}
	w.driverMods[handle] = mod
	if mod.provider == "native" {
		w.scanner = nativeScanner{client: c, readOnly: true}
	}
	undo := func(shutdown context.Context) error {
		if w.vdp[mod.provider] != c {
			// A previous close completed but reported a process error.
			return nil
		}
		select {
		case <-c.Done():
			// An exited fixture cannot receive more commands. Its process
			// claim has been released or retained for journal recovery.
			delete(w.driverMods, handle)
			if err := w.disconnect(mod.provider); err != nil {
				w.report(err)
			}
			return nil
		default:
		}
		if err := w.graph.Rollback(shutdown, receipt); err != nil {
			return err
		}
		delete(w.driverMods, handle)
		return w.disconnect(mod.provider)
	}
	return undo, err
}

func (w *workspace) invokeLocalDriver(ctx context.Context, mod *driverMod, a graph.Action) (string, error) {
	// Snapshot the exact provider before mutation. A stale or incompatible
	// installation may speak VDP v1 yet lack this backend or a reversible rule.
	nodes, err := w.graph.Query(ctx, graph.Selector{Provider: mod.provider, Kind: graph.VDP})
	if err != nil {
		return "", err
	}
	if !slices.ContainsFunc(nodes, func(n graph.Node) bool {
		if n.ID != a.Node || !slices.ContainsFunc(n.Actions, func(action graph.ActionSpec) bool {
			return action.Name == a.Name && action.Reversible
		}) {
			return false
		}
		return mod.backend == mod.provider || slices.ContainsFunc(n.Cells, func(cell graph.StateCell) bool {
			return cell.Name == "backend" && string(cell.Value) == string(raw(mod.backend))
		})
	}) {
		return "", errors.New("driver does not provide the approved reversible action and backend")
	}
	effect, err := w.graph.Invoke(graph.WithOwner(ctx, "mod "+mod.id), a)
	if err == nil && effect.UndoID == "" {
		err = errors.New("driver did not acknowledge reversible application")
	}
	return effect.UndoID, err
}
