package chromium

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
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

var browsers = []struct{ id, name, path string }{
	{"chrome", "Google Chrome", `Google\Chrome\Application\chrome.exe`},
	{"edge", "Microsoft Edge", `Microsoft\Edge\Application\msedge.exe`},
	{"brave", "Brave", `BraveSoftware\Brave-Browser\Application\brave.exe`},
}

func browserApp(id, name, path string) target.App {
	return target.App{ID: id, Name: name, Kind: target.KindChromium, ExePath: path, Vectors: []string{"cdp"}, UserDataDir: cdp.ProfileDir(id)}
}

func (*Driver) Scan(ctx context.Context) ([]target.App, error) {
	var apps []target.App
	for _, b := range browsers {
		for _, v := range []string{"ProgramFiles", "ProgramFiles(x86)", "LOCALAPPDATA"} {
			root := os.Getenv(v)
			if root == "" {
				continue
			}
			path := filepath.Join(root, b.path)
			if fi, err := os.Stat(path); err == nil && !fi.IsDir() {
				apps = append(apps, browserApp(b.id, b.name, path))
				break
			}
		}
	}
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
		for _, b := range browsers {
			if exe != filepath.Base(b.path) {
				continue
			}
			idx := slices.IndexFunc(apps, func(app target.App) bool { return app.ID == b.id })
			if idx < 0 {
				apps = append(apps, browserApp(b.id, b.name, p.ExePath))
				idx = len(apps) - 1
			}
			if strings.EqualFold(apps[idx].ExePath, p.ExePath) {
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
		if portArg == "0" && profile != "" && (a == nil || strings.EqualFold(profile, a.UserDataDir)) {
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
		isolated := profile != "" && strings.EqualFold(filepath.Clean(profile), a.UserDataDir)
		if !isolated {
			port = 0
		}
		a.Running = append(a.Running, target.ProcInfo{PID: p.PID, Isolated: isolated, IsMain: true, CDPPort: port})
	}
	return apps, nil
}

func Resolve(ctx context.Context, q string) (target.App, bool, error) {
	base := strings.ToLower(filepath.Base(q))
	for _, b := range browsers {
		if !strings.EqualFold(q, b.id) && !strings.EqualFold(q, b.name) && base != filepath.Base(b.path) && !(b.id == "edge" && strings.EqualFold(q, "msedge")) {
			continue
		}
		var path string
		if base == filepath.Base(b.path) {
			fi, err := os.Stat(q)
			if err == nil && fi.Mode().IsRegular() {
				path, err = filepath.Abs(q)
				if err != nil {
					return target.App{}, true, err
				}
			} else if q != filepath.Base(q) || !os.IsNotExist(err) {
				return target.App{}, true, fmt.Errorf("invalid browser executable %q", q)
			}
		}
		apps, err := New().Scan(ctx)
		if err != nil {
			return target.App{}, true, err
		}
		for _, app := range apps {
			if app.ID == b.id && (path == "" || strings.EqualFold(path, app.ExePath)) {
				return app, true, nil
			}
		}
		if path != "" {
			return browserApp(b.id, b.name, path), true, nil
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
		opts.Isolated = true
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
		if err := os.MkdirAll(app.UserDataDir, 0700); err != nil {
			return nil, err
		}
		args := []string{"--user-data-dir=" + app.UserDataDir, "--no-first-run", "--no-default-browser-check", "--disable-background-mode", "about:blank"}
		var err error
		res, err = cdp.Launch(ctx, app, opts, app.UserDataDir, args, nil)
		if err != nil {
			return nil, err
		}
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
