package session

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"

	"voodoo/internal/modpkg"
)

// LocalDriverRequest performs the same policy checks for CLI and MCP callers.
// Bind the exact bytes the caller inspected, even for unlocked local recipes.
func LocalDriverRequest(ctx context.Context, source string, locked bool) (Request, error) {
	pkg, err := modpkg.LoadLocalDriver(ctx, source, locked)
	if err != nil {
		return Request{}, err
	}
	return driverRequest(pkg, locked), nil
}

func driverRequest(pkg *modpkg.DriverPackage, locked bool) Request {
	r := Request{Target: "local", Name: pkg.Manifest.Mod.ID, From: pkg.ManifestPath, Value: raw(pkg.SHA256)}
	if locked {
		r.Action = "locked"
	}
	return r
}

func (w *workspace) applyLocalDriver(ctx context.Context, r Request) (any, error) {
	if w.id != "local" || r.Target != "local" || !filepath.IsAbs(r.From) || w.mods.Len() >= 64 {
		return nil, errors.New("expected a local driver manifest in an available local workspace")
	}
	locked := r.Action == "locked"
	pkg, err := modpkg.LoadLocalDriver(ctx, r.From, locked)
	if err != nil {
		return nil, err
	}
	// Also reject unrelated options such as window IDs and launch arguments.
	if !reflect.DeepEqual(r, driverRequest(pkg, locked)) {
		return nil, errors.New("driver request or manifest changed during apply")
	}
	return w.installLocalDriver(ctx, pkg.Manifest, pkg.Spec, pkg.Action)
}
