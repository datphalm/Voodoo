package electron

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"voodoo/internal/cdp"
	"voodoo/internal/target"
)

type Driver struct{ cdp.Runtime }

func New() *Driver { d := &Driver{}; d.Connect = d.Attach; return d }

func (d *Driver) Name() string { return string(target.KindElectron) }

type resolvedLayout struct {
	RootDir string
	ExePath string
	ResDir  string
	Hint    installHint
}

func (d *Driver) Scan(ctx context.Context) ([]target.App, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	osProcs, _ := cdp.Processes()
	hints := discoverInstallCandidates()

	seen := make(map[string]bool)
	for _, p := range osProcs {
		dir := filepath.Dir(p.ExePath)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if hasElectronResources(resourcesPath(dir)) {
			hints = append(hints, installHint{Dir: dir, Exe: p.ExePath})
		}
	}

	layouts := resolveLayouts(hints)
	sessions := target.LoadSessions()

	apps := make([]target.App, len(layouts))
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, lay := range layouts {
		if ctx.Err() != nil {
			break
		}
		sem <- struct{}{}
		wg.Go(func() {
			defer func() { <-sem }()
			apps[i], _ = buildApp(lay, osProcs, sessions)
		})
	}
	wg.Wait()

	var out []target.App
	usedIDs := map[string]int{}
	for i, app := range apps {
		if app.ID == "" {
			continue
		}
		if usedIDs[app.ID] != 0 {
			alt := slugify(filepath.Base(layouts[i].RootDir))
			if alt != "" && usedIDs[alt] == 0 {
				app.ID = alt
			}
			base := app.ID
			for usedIDs[app.ID] != 0 {
				usedIDs[base]++
				app.ID = base + "-" + strconv.Itoa(usedIDs[base])
			}
		}
		usedIDs[app.ID] = 1
		out = append(out, app)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].ID == out[j].ID {
			return out[i].ExePath < out[j].ExePath
		}
		return out[i].ID < out[j].ID
	})
	return out, ctx.Err()
}

func resolveLayouts(hints []installHint) []resolvedLayout {
	seenExe := map[string]bool{}
	seenRoot := map[string]bool{}
	var out []resolvedLayout

	for _, h := range hints {
		if h.Dir == "" {
			continue
		}
		cleanRoot := filepath.Clean(h.Dir)
		rootKey := strings.ToLower(cleanRoot)
		if seenRoot[rootKey] || shouldIgnoreDir(filepath.Base(cleanRoot)) {
			continue
		}
		seenRoot[rootKey] = true
		lay, ok := resolveSingleRoot(cleanRoot, h)
		if !ok {
			continue
		}
		exeKey := strings.ToLower(filepath.Clean(lay.ExePath))
		if seenExe[exeKey] {
			continue
		}
		seenExe[exeKey] = true
		out = append(out, lay)
	}
	return out
}

func hasElectronResources(resDir string) bool {
	if info, err := os.Stat(resDir); err != nil || !info.IsDir() {
		return false
	}
	for _, rel := range []string{"app.asar", "electron.asar"} {
		if st, err := os.Stat(filepath.Join(resDir, rel)); err == nil && !st.IsDir() {
			return true
		}
	}
	if st, err := os.Stat(filepath.Join(resDir, "app", "package.json")); err == nil && !st.IsDir() {
		parent := filepath.Dir(resDir)
		for _, dir := range []string{parent, filepath.Dir(parent)} {
			if _, err := os.Stat(filepath.Join(dir, "chrome_100_percent.pak")); err == nil {
				return true
			}
		}
	}
	return false
}

func shouldIgnoreDir(name string) bool {
	lower := strings.ToLower(name)
	if strings.HasPrefix(lower, ".") || strings.Contains(lower, ".update-") {
		return true
	}
	switch lower {
	case "temp", "packages", "install-state", "download-app", "locales", "resources":
		return true
	}
	return false
}

func buildApp(lay resolvedLayout, osProcs []cdp.Process, sessions map[string]target.Session) (target.App, bool) {
	fuses, err := ReadFuses(lay.ExePath)
	if err != nil {
		return target.App{}, false
	}
	res := InspectResources(lay.ResDir)

	exeBase := strings.TrimSuffix(filepath.Base(lay.ExePath), filepath.Ext(lay.ExePath))
	displayName := lay.Hint.Name
	if res.Name != "" && !strings.EqualFold(res.Name, "code-oss-dev") {
		displayName = res.Name
	}
	if displayName == "" {
		displayName = exeBase
	}
	id := slugify(exeBase)
	if id == "" {
		id = slugify(displayName)
	}

	app := target.App{
		ID:                     id,
		Name:                   displayName,
		Kind:                   target.KindElectron,
		Version:                res.Version,
		ExePath:                lay.ExePath,
		ResourcesDir:           lay.ResDir,
		AsarPath:               res.AsarPath,
		UserDataDir:            resolveUserDataDir(res.Name, exeBase, displayName),
		HasUnpackedApp:         res.HasUnpackedApp,
		HasAsarIntegrityHeader: res.HasAsarIntegrityHeader,
		Fuses:                  fuses,
	}
	app.Vectors = ComputeVectors(app)
	app.Running, app.ActivePort = matchAppProcesses(app, lay.RootDir, osProcs, sessions)
	return app, true
}

func matchAppProcesses(app target.App, rootDir string, osProcs []cdp.Process, sessions map[string]target.Session) ([]target.ProcInfo, int) {
	exeBase := filepath.Base(app.ExePath)
	rootPrefix := strings.ToLower(filepath.Clean(rootDir)) + string(filepath.Separator)
	isoDir := strings.ToLower(filepath.Clean(cdp.ProfileDir(app.ID)))

	var running []target.ProcInfo
	var mainPorts []int

	for _, p := range osProcs {
		if !strings.EqualFold(filepath.Base(p.ExePath), exeBase) {
			continue
		}
		if !strings.EqualFold(p.ExePath, app.ExePath) && !strings.HasPrefix(strings.ToLower(filepath.Clean(p.ExePath)), rootPrefix) {
			continue
		}
		cmdLine := cdp.CommandLine(p.PID)
		isMain := cdp.FlagValue(cmdLine, "--type=") == ""
		ud := cdp.FlagValue(cmdLine, "--user-data-dir=")
		cleanUD := strings.ToLower(filepath.Clean(ud))
		isIso := ud != "" && cleanUD == isoDir
		cdpPort := 0
		if isMain {
			cdpPort, _ = strconv.Atoi(cdp.FlagValue(cmdLine, "--remote-debugging-port="))
			if cdpPort > 0 && !isIso {
				mainPorts = append(mainPorts, cdpPort)
			}
		}
		running = append(running, target.ProcInfo{
			PID:      p.PID,
			IsMain:   isMain,
			Isolated: isIso,
			CDPPort:  cdpPort,
		})
	}
	if len(running) == 0 {
		return nil, 0
	}
	if app.RequiresIsolation() {
		return running, 0
	}

	if sess, ok := sessions[target.SessionKey(app.ID, false)]; ok && sess.Port > 0 {
		mainPorts = append(mainPorts, sess.Port)
	}
	if p := cdp.ActivePort(app.UserDataDir); p > 0 {
		mainPorts = append(mainPorts, p)
	}

	seen := map[int]bool{}
	for _, port := range mainPorts {
		if port <= 0 || port > 65535 || seen[port] {
			continue
		}
		seen[port] = true
		owner := cdp.ListenerPID(port)
		idx := cdp.IndexOfPID(running, owner)
		if owner > 0 && idx >= 0 && !running[idx].Isolated && cdp.Alive(port) {
			running[idx].CDPPort = port
			return running, port
		}
	}
	return running, 0
}

func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	return strings.TrimRight(b.String(), "-")
}

// AppFromExe builds a target descriptor when attaching to an arbitrary binary path.
func AppFromExe(exePath string) (target.App, error) {
	abs, err := filepath.Abs(exePath)
	if err != nil {
		return target.App{}, err
	}
	if _, err := os.Stat(abs); err != nil {
		return target.App{}, err
	}
	dir := filepath.Dir(abs)
	resDir := resourcesPath(dir)

	osProcs, _ := cdp.Processes()
	app, ok := buildApp(resolvedLayout{RootDir: dir, ExePath: abs, ResDir: resDir}, osProcs, target.LoadSessions())
	if !ok || (!app.Fuses.Present && !hasElectronResources(resDir)) {
		return target.App{}, fmt.Errorf("%s is not an Electron runtime; use a browser ID or a CEF/WebView2 endpoint from scan", abs)
	}
	return app, nil
}

// ResolveApp resolves a target app by executable path, ID, display name, or unique partial match.
func ResolveApp(ctx context.Context, drv target.Driver, query string) (target.App, error) {
	if st, err := os.Stat(query); err == nil && !st.IsDir() {
		return AppFromExe(query)
	}
	apps, err := drv.Scan(ctx)
	if err != nil {
		return target.App{}, err
	}

	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" {
		return target.App{}, fmt.Errorf("target app query is required; run `voodoo scan` to list apps")
	}
	if q == "vscode" || q == "vs-code" {
		q = "code"
	}

	var partial []target.App
	for _, a := range apps {
		if strings.EqualFold(a.ID, q) || strings.EqualFold(a.Name, q) {
			return a, nil
		}
		if strings.Contains(strings.ToLower(a.ID), q) ||
			strings.Contains(strings.ToLower(a.Name), q) ||
			strings.Contains(strings.ToLower(filepath.Base(a.ExePath)), q) {
			partial = append(partial, a)
		}
	}
	if len(partial) == 1 {
		return partial[0], nil
	}
	if len(partial) > 1 {
		ids := make([]string, len(partial))
		for i, a := range partial {
			ids[i] = a.ID
		}
		return target.App{}, fmt.Errorf("ambiguous target %q matched: %s", query, strings.Join(ids, ", "))
	}
	return target.App{}, fmt.Errorf("target %q not found; run `voodoo scan` to inspect installed apps", query)
}
