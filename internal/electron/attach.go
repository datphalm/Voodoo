package electron

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

func (d *Driver) Attach(ctx context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if opts.URL != "" {
		return nil, fmt.Errorf("--url requires a Chromium target")
	}
	if app.RequiresIsolation() {
		if opts.Relaunch {
			return nil, fmt.Errorf("refusing to relaunch %s with a primary profile; use --isolated", app.ID)
		}
		opts.Isolated = true
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}

	if !opts.Relaunch {
		if res, ok := cdp.Reuse(ctx, app, opts); ok {
			return res, nil
		}
	}

	var mainProcs []target.ProcInfo
	mainPID := 0
	for _, p := range app.Running {
		if opts.Isolated && p.IsMain && p.Isolated {
			return nil, fmt.Errorf("isolated %s is running without a matching CDP endpoint", app.ID)
		}
		if !p.Isolated {
			mainProcs = append(mainProcs, p)
			if p.IsMain || mainPID == 0 {
				mainPID = p.PID
			}
		}
	}
	if len(mainProcs) > 0 && !opts.Isolated {
		if !opts.Relaunch {
			return nil, fmt.Errorf(
				"%s is already running without CDP (main PID %d, %d process(es)); single-instance lock will reject debug attach — re-run with --relaunch to restart cleanly or --isolated for a parallel profile",
				app.ID, mainPID, len(mainProcs),
			)
		}
		if err := terminateAppProcs(mainProcs, 2*time.Second); err != nil {
			return nil, fmt.Errorf("failed closing existing %s processes: %w", app.ID, err)
		}
	}

	userDataDir := app.UserDataDir
	var args []string
	var extraEnv []string
	if opts.Isolated {
		userDataDir = cdp.ProfileDir(app.ID)
		if err := os.MkdirAll(userDataDir, 0o755); err != nil {
			return nil, err
		}
		args = append(args, "--user-data-dir="+userDataDir)
		extraEnv = isolatedEnv(app.ID, userDataDir)
		if strings.EqualFold(app.ID, "discord") || strings.EqualFold(filepath.Base(app.ExePath), "Discord.exe") {
			args = append(args, "--multi-instance")
		}
	}
	return cdp.Launch(ctx, app, opts, userDataDir, args, extraEnv)
}
