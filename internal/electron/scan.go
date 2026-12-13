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
	osProcs, _ := cdp.Processes()
	hints := discoverInstallCandidates()

	seen := make(map[string]bool)
	for _, p := range osProcs {
		dir := filepath.Dir(p.ExePath)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		if hasElectronResources(filepath.Join(dir, "resources")) {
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
		if count := usedIDs[app.ID]; count > 0 {
			if pSlug := slugify(filepath.Base(layouts[i].RootDir)); pSlug != "" && pSlug != app.ID {
				app.ID = pSlug
			} else {
				app.ID = app.ID + "-" + strconv.Itoa(count+1)
			}
		}
		usedIDs[app.ID]++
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

func resolveSingleRoot(root string, hint installHint) (resolvedLayout, bool) {
	directRes := filepath.Join(root, "resources")
	if hasElectronResources(directRes) {
		if exe := pickMainExe(root, hint.Exe); exe != "" {
			return resolvedLayout{RootDir: root, ExePath: exe, ResDir: directRes, Hint: hint}, true
		}
	}

	entries, err := os.ReadDir(root)
	if err != nil {
		return resolvedLayout{}, false
	}

	var versionDirs []string
	for _, ent := range entries {
		if !ent.IsDir() || shouldIgnoreDir(ent.Name()) {
			continue
		}
		sub := filepath.Join(root, ent.Name())
		if hasElectronResources(filepath.Join(sub, "resources")) {
			versionDirs = append(versionDirs, sub)
		}
	}
	if len(versionDirs) == 0 {
		return resolvedLayout{}, false
	}

	sort.Slice(versionDirs, func(i, j int) bool {
		return CompareVersion(filepath.Base(versionDirs[i]), filepath.Base(versionDirs[j])) > 0
	})

	for _, bestSub := range versionDirs {
		resDir := filepath.Join(bestSub, "resources")
		// Squirrel layout keeps the real runtime binary inside the versioned folder.
		if exe := pickMainExe(bestSub, ""); exe != "" {
			return resolvedLayout{RootDir: root, ExePath: exe, ResDir: resDir, Hint: hint}, true
		}
		// Split layout (e.g. VS Code) keeps the binary in root and resources in a commit dir.
		if exe := pickMainExe(root, hint.Exe); exe != "" {
			return resolvedLayout{RootDir: root, ExePath: exe, ResDir: resDir, Hint: hint}, true
		}
	}
	return resolvedLayout{}, false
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

func pickMainExe(dir, hintExe string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	hintBase := strings.ToLower(filepath.Base(hintExe))

	bestPath := ""
	var bestScore int64
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		name := ent.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".exe") || isHelperExe(lower) {
			continue
		}
		info, err := ent.Info()
		// Real Electron runtime binaries statically link Chromium/V8 (>15 MB), filtering tiny stubs.
		if err != nil || info.Size() < 15*1024*1024 {
			continue
		}
		score := info.Size()
		if hintExe != "" && lower == hintBase {
			score += 1 << 40
		}
		if strings.EqualFold(strings.TrimSuffix(name, filepath.Ext(name)), filepath.Base(dir)) {
			score += 1 << 39
		}
		if score > bestScore {
			bestScore = score
			bestPath = filepath.Join(dir, name)
		}
	}
	return bestPath
}

func isHelperExe(lower string) bool {
	switch lower {
	case "update.exe", "squirrel.exe", "elevate.exe", "updater_bootstrap.exe", "updater_launcher.exe":
		return true
	}
	return strings.HasPrefix(lower, "unins") ||
		strings.Contains(lower, "crashpad") ||
		strings.HasSuffix(lower, "launcher.exe")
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
		if owner := cdp.ListenerPID(port); owner > 0 {
			idx := cdp.IndexOfPID(running, owner)
			if idx < 0 || running[idx].Isolated {
				continue
			}
			running[idx].CDPPort = port
		}
		if cdp.Alive(port) {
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
	resDir := filepath.Join(dir, "resources")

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
