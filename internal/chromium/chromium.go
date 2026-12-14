package chromium

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

type Driver struct{ cdp.Runtime }

func New() *Driver           { d := &Driver{}; d.Connect = d.Attach; return d }
func (*Driver) Name() string { return string(target.KindChromium) }

type browser struct{ id, name, path string }

func browserApp(id, name, path string) target.App {
	return target.App{ID: id, Name: name, Kind: target.KindChromium, ExePath: path, Vectors: []string{"cdp"}, UserDataDir: cdp.ProfileDir(id)}
}

func (*Driver) Scan(ctx context.Context) ([]target.App, error) {
	return scan(ctx, browserList())
}

func scan(ctx context.Context, browsers []browser) ([]target.App, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	apps := installedBrowsers(browsers)
	listeners := cdp.Listeners()
	owners := make(map[int]bool, len(listeners))
	for _, pid := range listeners {
		owners[pid] = true
	}
	procs, _ := cdp.Processes()
	for _, p := range procs {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		exe := strings.ToLower(filepath.Base(p.ExePath))
		var a *target.App
		id := browserID(p.ExePath)
		for _, b := range browsers {
			if id != b.id || b.path == "" {
				continue
			}
			idx := slices.IndexFunc(apps, func(app target.App) bool { return app.ID == b.id })
			if idx < 0 {
				apps = append(apps, browserApp(b.id, b.name, p.ExePath))
				idx = len(apps) - 1
			}
			if sameBrowser(apps[idx].ExePath, p.ExePath) {
				a = &apps[idx]
			}
			break
		}
		if a == nil {
			if !owners[p.PID] {
				continue
			}
			if exe != "msedgewebview2.exe" {
				dir := filepath.Dir(p.ExePath)
				// OBS bundles CEF with its browser source, outside bin/64bit.
				if exe == "obs64.exe" {
					dir = filepath.Join(dir, "..", "..", "obs-plugins", "64bit")
				}
				if fi, err := os.Stat(filepath.Join(dir, "libcef.dll")); err != nil || !fi.Mode().IsRegular() {
					continue
				}
			}
		}
		cmd := cdp.CommandLine(p.PID)
		if cmd == "" || cdp.FlagValue(cmd, "--type=") != "" {
			continue
		}
		profile := cdp.FlagValue(cmd, "--user-data-dir=")
		portArg := cdp.FlagValue(cmd, "--remote-debugging-port=")
		port, _ := strconv.Atoi(portArg)
		if portArg == "0" && profile != "" && (a == nil || samePath(profile, a.UserDataDir)) {
			port = cdp.ActivePort(profile)
		}
		if listeners[port] != p.PID {
			port = 0
		}
		if a == nil {
			if port == 0 || !cdp.Alive(port) {
				continue
			}
			family := "cef"
			if exe == "msedgewebview2.exe" {
				family = "webview2"
			}
			id := family + "-" + strconv.Itoa(p.PID)
			apps = append(apps, target.App{ID: id, Name: family + " (" + exe + ")", Kind: target.KindChromium, ExePath: p.ExePath, UserDataDir: profile, ActivePort: port, Vectors: []string{"cdp"}, Running: []target.ProcInfo{{PID: p.PID, IsMain: true, CDPPort: port}}})
			continue
		}
		isolated := profile != "" && samePath(profile, a.UserDataDir)
		if !isolated {
			port = 0
		}
		a.Running = append(a.Running, target.ProcInfo{PID: p.PID, Isolated: isolated, IsMain: true, CDPPort: port})
	}
	return apps, nil
}

func samePath(a, b string) bool {
	return a == b || runtime.GOOS == "windows" && strings.EqualFold(a, b)
}

func Resolve(ctx context.Context, q string) (target.App, bool, error) {
	id := browserID(q)
	catalog := browserList()
	for _, b := range catalog {
		if !strings.EqualFold(q, b.id) && !strings.EqualFold(q, b.name) && id != b.id && !(b.id == "edge" && strings.EqualFold(q, "msedge")) {
			continue
		}
		// Bare names use installed browser discovery. Require an explicit
		// directory to select an executable from the working directory.
		if id == b.id && q != filepath.Base(q) {
			path, err := filepath.Abs(q)
			if err != nil {
				return target.App{}, true, err
			}
			fi, err := os.Stat(path)
			if err != nil || !fi.Mode().IsRegular() || runtime.GOOS != "windows" && fi.Mode().Perm()&0111 == 0 {
				return target.App{}, true, fmt.Errorf("invalid browser executable %q", q)
			}
			// Scope process discovery to this installation, including
			// browsers outside PATH and the standard application folders.
			b.path = path
			catalog = []browser{b}
		}
		apps, err := scan(ctx, catalog)
		if err != nil {
			return target.App{}, true, err
		}
		for _, app := range apps {
			if app.ID == b.id {
				return app, true, nil
			}
		}
		return target.App{}, true, fmt.Errorf("%s is not installed", b.name)
	}
	return target.App{}, false, nil
}

func (*Driver) Attach(ctx context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, error) {
	if opts.Relaunch {
		return nil, errors.New("Chromium never relaunches an existing browser; use --isolated")
	}
	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}
	if app.ActivePort != 0 {
		if opts.Port != app.ActivePort || opts.Isolated {
			return nil, fmt.Errorf("existing embedded CDP target requires --port %d without --isolated", app.ActivePort)
		}
	} else {
		if !filepath.IsAbs(app.ExePath) || app.ID == "" || browserID(app.ExePath) != app.ID ||
			!samePath(app.UserDataDir, cdp.ProfileDir(app.ID)) {
			return nil, errors.New("expected a known Chromium executable and its isolated profile")
		}
		opts.Isolated = true
	}
	if opts.URL == "chrome://dino/" && (app.ID != "chrome" || !opts.Isolated) {
		return nil, errors.New("the runner requires isolated Chrome")
	}
	if err := cdp.ValidateURL(opts.URL); err != nil {
		return nil, err
	}
	res, ok := cdp.Reuse(ctx, app, opts)
	if !ok {
		if app.ActivePort != 0 {
			return nil, errors.New("embedded CDP listener is no longer available")
		}
		for _, p := range app.Running {
			if p.Isolated {
				return nil, errors.New("isolated profile is already running without a matching CDP endpoint")
			}
		}
		args := []string{"--user-data-dir=" + app.UserDataDir, "--no-first-run", "--no-default-browser-check", "--disable-background-mode", "about:blank"}
		return cdp.LaunchBrowser(ctx, app, opts, app.UserDataDir, args)
	}
	if opts.URL != "" || opts.Tab != "" {
		if err := cdp.SelectTab(ctx, res, opts, false); err != nil {
			return nil, err
		}
	}
	return res, nil
}

func (*Driver) Undo(ctx context.Context, app target.App, opts target.UndoOptions) (*target.UndoResult, error) {
	if app.ActivePort != 0 && opts.Isolated {
		return nil, errors.New("embedded CDP targets have no isolated session")
	}
	res, ok, err := cdp.UndoLive(ctx, app, opts)
	if err != nil {
		return nil, err
	}
	if !ok && res.CDPRestoredPages == 0 {
		return nil, fmt.Errorf("no active injection for %s", app.ID)
	}
	return res, nil
}
