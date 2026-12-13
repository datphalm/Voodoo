package electron

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"voodoo/internal/target"
)

type Driver struct{}

func New() *Driver { return &Driver{} }

func (d *Driver) Name() string { return string(target.KindElectron) }

type resolvedLayout struct {
	RootDir string
	ExePath string
	ResDir  string
	Hint    installHint
}

var probeHTTP = &http.Client{
	Timeout: 150 * time.Millisecond,
	Transport: &http.Transport{
		DisableKeepAlives: true,
		DialContext:       (&net.Dialer{Timeout: 80 * time.Millisecond}).DialContext,
	},
}

func (d *Driver) Scan(ctx context.Context) ([]target.App, error) {
	osProcs, _ := listOSProcesses()
	hints := discoverInstallCandidates()

	for _, p := range osProcs {
		dir := filepath.Dir(p.ExePath)
		if hasElectronResources(filepath.Join(dir, "resources")) {
			hints = append(hints, installHint{Dir: dir, Exe: p.ExePath})
		}
	}

	layouts := resolveLayouts(hints)
	sessions := target.LoadSessions()

	apps := make([]target.App, len(layouts))
	valid := make([]bool, len(layouts))

	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for i, lay := range layouts {
		wg.Add(1)
		go func(idx int, l resolvedLayout) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			if app, ok := buildApp(l, osProcs, sessions); ok {
				apps[idx] = app
				valid[idx] = true
			}
		}(i, lay)
	}
	wg.Wait()

	var out []target.App
	usedIDs := map[string]int{}
	for i, ok := range valid {
		if !ok {
			continue
		}
		app := apps[i]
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

		lay, ok := resolveSingleRoot(cleanRoot, h)
		if !ok {
			continue
		}
		exeKey := strings.ToLower(filepath.Clean(lay.ExePath))
		if seenExe[exeKey] {
			continue
		}
		seenRoot[rootKey] = true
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

func buildApp(lay resolvedLayout, osProcs []osProc, sessions map[string]target.Session) (target.App, bool) {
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

func isolatedProfileDir(appID string) string {
	return filepath.Join(target.DataDir(), "profiles", appID)
}

func matchAppProcesses(app target.App, rootDir string, osProcs []osProc, sessions map[string]target.Session) ([]target.ProcInfo, int) {
	exeBase := filepath.Base(app.ExePath)
	rootPrefix := strings.ToLower(filepath.Clean(rootDir)) + string(filepath.Separator)
	isoDir := strings.ToLower(filepath.Clean(isolatedProfileDir(app.ID)))

	var running []target.ProcInfo
	var mainPorts []int
	isoPrefix := isoDir + string(filepath.Separator)
	for _, p := range osProcs {
		cleanP := strings.ToLower(filepath.Clean(p.ExePath))
		if !strings.EqualFold(cleanP, app.ExePath) &&
			!(strings.EqualFold(filepath.Base(cleanP), exeBase) && strings.HasPrefix(cleanP, rootPrefix)) {
			continue
		}
		cmdLine := queryProcessCmdLine(p.PID)
		isMain := !strings.Contains(cmdLine, " --type=") && !strings.HasPrefix(cmdLine, "--type=")
		ud := parseFlagValue(cmdLine, "--user-data-dir=")
		cleanUD := strings.ToLower(filepath.Clean(ud))
		isIso := ud != "" && (cleanUD == isoDir || strings.HasPrefix(cleanUD, isoPrefix))
		cdpPort := 0
		if isMain {
			cdpPort, _ = strconv.Atoi(parseFlagValue(cmdLine, "--remote-debugging-port="))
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

	if sess, ok := sessions[target.SessionKey(app.ID, false)]; ok && sess.Port > 0 {
		mainPorts = append(mainPorts, sess.Port)
	}
	if p := readDevToolsActivePort(app.UserDataDir); p > 0 {
		mainPorts = append(mainPorts, p)
	}

	seen := map[int]bool{}
	for _, port := range mainPorts {
		if port <= 0 || port > 65535 || seen[port] {
			continue
		}
		seen[port] = true
		if owner := listeningPIDOnPort(port); owner > 0 {
			idx := indexOfPID(running, owner)
			if idx < 0 || running[idx].Isolated {
				continue
			}
			running[idx].CDPPort = port
		}
		if isCDPPortAlive(port) {
			return running, port
		}
	}
	return running, 0
}

func indexOfPID(procs []target.ProcInfo, pid int) int {
	for i, p := range procs {
		if p.PID == pid {
			return i
		}
	}
	return -1
}

func mergeEnv(base, overrides []string) []string {
	out := make([]string, 0, len(base)+len(overrides))
	overrideKeys := map[string]bool{}
	for _, kv := range overrides {
		if k, _, ok := strings.Cut(kv, "="); ok {
			overrideKeys[strings.ToUpper(k)] = true
		}
	}
	for _, kv := range base {
		if k, _, ok := strings.Cut(kv, "="); ok && overrideKeys[strings.ToUpper(k)] {
			continue
		}
		out = append(out, kv)
	}
	return append(out, overrides...)
}

func parseFlagValue(cmdLine, prefix string) string {
	idx := strings.Index(cmdLine, prefix)
	if idx < 0 {
		return ""
	}
	rest := cmdLine[idx+len(prefix):]
	if strings.HasPrefix(rest, `"`) {
		rest = rest[1:]
		if end := strings.IndexByte(rest, '"'); end >= 0 {
			return rest[:end]
		}
		return rest
	}
	if end := strings.IndexAny(rest, " \t\r\n"); end >= 0 {
		return rest[:end]
	}
	return rest
}

func readDevToolsActivePort(userDataDir string) int {
	if userDataDir == "" {
		return 0
	}
	raw, err := os.ReadFile(filepath.Join(userDataDir, "DevToolsActivePort"))
	if err != nil {
		return 0
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(raw)), "\n")
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || port <= 0 || port > 65535 {
		return 0
	}
	return port
}

func isCDPPortAlive(port int) bool {
	resp, err := probeHTTP.Get("http://127.0.0.1:" + strconv.Itoa(port) + "/json/version")
	if err != nil {
		return false
	}
	_ = resp.Body.Close()
	return resp.StatusCode == http.StatusOK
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
	if _, err := os.Stat(resDir); err != nil {
		resDir = ""
	}
	osProcs, _ := listOSProcesses()
	app, ok := buildApp(resolvedLayout{RootDir: dir, ExePath: abs, ResDir: resDir}, osProcs, target.LoadSessions())
	if !ok {
		return target.App{}, os.ErrInvalid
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
