package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"voodoo/internal/journal"
	"voodoo/internal/sandbox"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

func TargetKey(app string, isolated bool) string {
	if app == "" || app == "local" {
		return app
	}
	if strings.HasSuffix(app, ":isolated") {
		return app
	}
	if isolated {
		return target.SessionKey(app, true)
	}
	all := target.LoadSessions()
	if _, ok := all[app]; !ok {
		if _, ok = all[target.SessionKey(app, true)]; ok {
			return target.SessionKey(app, true)
		}
	}
	return app
}

func Do(ctx context.Context, op string, r Request) (json.RawMessage, error) {
	info, _ := sidecar.Active(ctx)
	if info == nil {
		switch op {
		case "studio.status", "expose.status", "relay.status", "studio.stop", "expose.stop", "replay.stop", "relay.leave", "layer.detach", "graft.detach":
			return raw(map[string]bool{"running": false}), nil
		case "vdp.list", "layer.list", "graft.list", "watch.status":
			return raw([]any{}), nil
		case "undo.mod", "undo.handle", "undo.target", "native.tool", "vdp.disconnect", "diff.drop", "diff.compare", "watch.stop", "watch.remove", "trace.snapshot", "trace.stop", "shader.undo":
			return nil, errors.New("no active session")
		}
		if r.Target != "" && r.Target != "local" {
			if _, ok := target.LoadSessions()[r.Target]; !ok {
				return nil, fmt.Errorf("no connected target %q, run attach first", r.Target)
			}
		}
		var err error
		info, _, err = sidecar.Ensure(ctx, 0)
		if err != nil {
			return nil, err
		}
	}
	return sidecar.Call(ctx, info, op, r)
}

func Doctor(ctx context.Context) (json.RawMessage, error) {
	info, status := sidecar.Active(ctx)
	type app struct {
		ID       string `json:"id"`
		PID      int    `json:"pid"`
		Isolated bool   `json:"isolated"`
		Managed  bool   `json:"managed"`
	}
	diagnostic := map[string]any{"version": target.Version, "go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH, "sidecar": status}
	verify, cancel := context.WithTimeout(ctx, 2*time.Second)
	err := journal.Default().Verify(verify)
	cancel()
	switch {
	case errors.Is(err, os.ErrNotExist):
		diagnostic["wal"] = "absent"
	case err != nil:
		diagnostic["wal"] = "error"
	default:
		diagnostic["wal"] = "verified"
	}
	apps := make(map[string]app)
	for key, s := range target.LoadSessions() {
		apps[key] = app{s.AppID, s.PID, s.Isolated, s.Managed}
	}
	diagnostic["sessions"] = apps
	mods := make(map[string]string)
	for key, r := range target.LoadAppliedMods() {
		mods[key] = r.ModID
	}
	diagnostic["mods"] = mods
	if info != nil && info.ControlToken != "" {
		if data, err := sidecar.Call(ctx, info, "studio.status", Request{}); err == nil {
			diagnostic["studio"] = data
		}
	}
	return sandbox.Doctor(diagnostic)
}

func UndoAll(ctx context.Context, drv target.Driver, resolve func(context.Context, string) (target.App, error), relaunch bool) (any, error) {
	var out []any
	var failures []error
	record := func(result any, err error) {
		if err != nil {
			failures = append(failures, err)
		} else {
			out = append(out, result)
		}
	}
	if info, _ := sidecar.Active(ctx); info != nil && info.ControlToken != "" {
		record(sidecar.Call(ctx, info, "undo.all", Request{}))
	}
	undo := func(id string, opts target.UndoOptions) {
		app, err := resolve(ctx, id)
		if err != nil {
			failures = append(failures, err)
			return
		}
		record(drv.Undo(ctx, app, opts))
	}
	for _, s := range target.LoadSessions() {
		if s.KeeperToken != "" && !s.Managed {
			undo(s.AppID, target.UndoOptions{Isolated: s.Isolated})
		}
	}
	for _, rec := range target.LoadPatches() {
		undo(rec.AppID, target.UndoOptions{Relaunch: relaunch})
	}
	if len(failures) == 0 {
		if _, err := sidecar.Stop(ctx); err != nil {
			return nil, err
		}
		if err := undoPackages(ctx); err != nil {
			failures = append(failures, err)
		}
	}
	return map[string]any{"restored": out}, errors.Join(failures...)
}
