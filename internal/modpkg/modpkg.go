package modpkg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/target"
)

const (
	maxManifestBytes = 64 * 1024
	maxEntryBytes    = 2 * 1024 * 1024
)

var (
	validCaps = map[string]bool{
		"sidecar": true,
		"room":    true,
		"bus":     true,
		"state":   true,
		"relay":   true,
		"net":     true,
	}
	daemonCaps = map[string]bool{
		"sidecar": true,
		"room":    true,
		"bus":     true,
		"state":   true,
		"relay":   true,
	}
)

type ModMeta struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Version      string   `json:"version"`
	Description  string   `json:"description,omitempty"`
	Entry        string   `json:"entry"`
	Targets      []string `json:"targets"`
	Capabilities []string `json:"capabilities,omitempty"`
}

type Anchors struct {
	Selectors []string `json:"selectors,omitempty"`
	Globals   []string `json:"globals,omitempty"`
	Bridges   []string `json:"bridges,omitempty"`
}

type Manifest struct {
	Mod     ModMeta `json:"mod"`
	Anchors Anchors `json:"anchors"`
}

type LoadedMod struct {
	Manifest     Manifest
	Dir          string
	ManifestPath string
	EntryPath    string
	Source       string
	Cached       bool
}

type ApplyOptions struct {
	Source       string
	AppQuery     string
	Mode         target.InjectMode
	Watch        bool
	DryRun       bool
	ForceSidecar bool
	Attach       target.AttachOptions
	HTTPClient   *http.Client
}

type ApplyResult struct {
	Mod          ModMeta                `json:"mod"`
	ManifestPath string                 `json:"manifestPath"`
	EntryPath    string                 `json:"entryPath"`
	Cached       bool                   `json:"cached,omitempty"`
	AutoSidecar  bool                   `json:"autoSidecar,omitempty"`
	Targets      []*target.InjectResult `json:"targets"`
}

func ParseManifest(data []byte) (Manifest, error) {
	raw, err := ParseTOML(data)
	if err != nil {
		return Manifest{}, err
	}
	for k := range raw {
		if k != "mod" && k != "anchors" {
			return Manifest{}, fmt.Errorf("mod.toml: unsupported top-level key or section %q", k)
		}
	}

	modTbl, ok := raw["mod"].(map[string]any)
	if !ok {
		return Manifest{}, errors.New("mod.toml: missing [mod] section")
	}

	var m Manifest
	strFields := map[string]*string{
		"id": &m.Mod.ID, "name": &m.Mod.Name, "version": &m.Mod.Version,
		"description": &m.Mod.Description, "entry": &m.Mod.Entry,
	}
	sliceFields := map[string]*[]string{"targets": &m.Mod.Targets, "capabilities": &m.Mod.Capabilities}
	for k, v := range modTbl {
		if dst := strFields[k]; dst != nil {
			if *dst, ok = v.(string); !ok {
				return Manifest{}, fmt.Errorf("mod.toml: mod.%s must be a string", k)
			}
		} else if dst := sliceFields[k]; dst != nil {
			if *dst, ok = v.([]string); !ok {
				return Manifest{}, fmt.Errorf("mod.toml: mod.%s must be a string array", k)
			}
		} else {
			return Manifest{}, fmt.Errorf("mod.toml: unknown [mod] key %q", k)
		}
	}

	if rawAnchors, exists := raw["anchors"]; exists {
		ancTbl, ok := rawAnchors.(map[string]any)
		if !ok {
			return Manifest{}, errors.New("mod.toml: [anchors] must be a section")
		}
		ancFields := map[string]*[]string{
			"selectors": &m.Anchors.Selectors, "globals": &m.Anchors.Globals, "bridges": &m.Anchors.Bridges,
		}
		for k, v := range ancTbl {
			dst := ancFields[k]
			if dst == nil {
				return Manifest{}, fmt.Errorf("mod.toml: unknown [anchors] key %q", k)
			}
			vals, ok := v.([]string)
			if !ok {
				return Manifest{}, fmt.Errorf("mod.toml: anchors.%s must be a string array", k)
			}
			*dst = nonEmptyTrimmed(vals)
		}
	}

	m.Mod.ID = strings.TrimSpace(m.Mod.ID)
	if !isValidModID(m.Mod.ID) {
		return Manifest{}, fmt.Errorf("mod.toml: invalid mod.id %q (use 1-64 alphanumeric, '.', '_', '-' chars)", m.Mod.ID)
	}
	if m.Mod.Name = strings.TrimSpace(m.Mod.Name); m.Mod.Name == "" {
		m.Mod.Name = m.Mod.ID
	}
	if m.Mod.Version = strings.TrimSpace(m.Mod.Version); m.Mod.Version == "" {
		m.Mod.Version = "0.1.0"
	}
	m.Mod.Description = strings.TrimSpace(m.Mod.Description)
	if m.Mod.Entry == "" {
		m.Mod.Entry = "mod.js"
	}
	cleanEntry, err := validateEntryPath(m.Mod.Entry)
	if err != nil {
		return Manifest{}, fmt.Errorf("mod.toml: invalid mod.entry %q: %w", m.Mod.Entry, err)
	}
	m.Mod.Entry = cleanEntry

	m.Mod.Targets = nonEmptyTrimmed(m.Mod.Targets)
	if len(m.Mod.Targets) == 0 {
		m.Mod.Targets = []string{"*"}
	}

	caps := make([]string, 0, len(m.Mod.Capabilities))
	seenCap := make(map[string]bool, len(m.Mod.Capabilities))
	for _, rawCap := range m.Mod.Capabilities {
		c := strings.ToLower(strings.TrimSpace(rawCap))
		if c == "" {
			continue
		}
		if !validCaps[c] {
			return Manifest{}, fmt.Errorf("mod.toml: unsupported capability %q", rawCap)
		}
		if !seenCap[c] {
			seenCap[c] = true
			caps = append(caps, c)
		}
	}
	m.Mod.Capabilities = caps
	return m, nil
}

func (m Manifest) NeedsSidecar() bool {
	for _, c := range m.Mod.Capabilities {
		if daemonCaps[c] {
			return true
		}
	}
	return false
}

func (m Manifest) MatchesApp(app target.App) bool {
	for _, t := range m.Mod.Targets {
		if t == "*" {
			return true
		}
		q := normalizeTargetName(t)
		if q == "" {
			continue
		}
		if strings.EqualFold(app.ID, q) || strings.EqualFold(app.Name, q) || strings.EqualFold(app.Name, t) {
			return true
		}
	}
	return false
}

func Load(ctx context.Context, source string, client *http.Client) (*LoadedMod, error) {
	src := strings.TrimSpace(source)
	if src == "" {
		return nil, errors.New("mod path, ID, or https:// URL is required")
	}

	lower := strings.ToLower(src)
	if strings.HasPrefix(lower, "http://") {
		return nil, errors.New("remote mods require https:// (insecure http:// rejected)")
	}
	if strings.HasPrefix(lower, "https://") {
		return loadRemote(ctx, src, client)
	}

	manifestPath, err := resolveLocalManifestPath(src)
	if err != nil {
		return nil, err
	}
	absManifest, err := filepath.Abs(manifestPath)
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(absManifest)
	if err != nil {
		return nil, err
	}
	if len(raw) > maxManifestBytes {
		return nil, fmt.Errorf("%s exceeds %d byte manifest cap", absManifest, maxManifestBytes)
	}
	m, err := ParseManifest(raw)
	if err != nil {
		return nil, err
	}

	dir := filepath.Dir(absManifest)
	entryPath, err := resolveContainedFile(dir, m.Mod.Entry)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(entryPath)
	if err != nil {
		return nil, fmt.Errorf("missing mod entry %s: %w", entryPath, err)
	}
	if info.IsDir() || info.Size() == 0 {
		return nil, fmt.Errorf("mod entry %s must be a non-empty file", entryPath)
	}
	if info.Size() > maxEntryBytes {
		return nil, fmt.Errorf("mod entry %s exceeds %d byte cap", entryPath, maxEntryBytes)
	}

	return &LoadedMod{
		Manifest:     m,
		Dir:          dir,
		ManifestPath: absManifest,
		EntryPath:    entryPath,
		Source:       absManifest,
	}, nil
}

func Apply(ctx context.Context, drv target.Driver, resolve func(context.Context, string) (target.App, error), opts ApplyOptions) (*ApplyResult, error) {
	loaded, err := Load(ctx, opts.Source, opts.HTTPClient)
	if err != nil {
		return nil, err
	}
	apps, err := resolveApplyTargets(ctx, drv, resolve, loaded.Manifest, opts)
	if err != nil {
		return nil, err
	}

	useSidecar := opts.ForceSidecar || loaded.Manifest.NeedsSidecar()
	autoSidecar := !opts.ForceSidecar && loaded.Manifest.NeedsSidecar()
	mode := opts.Mode
	if mode == "" {
		mode = target.ModeCDP
	}

	if opts.Watch {
		if len(apps) != 1 {
			return nil, errors.New("--watch requires a single target app")
		}
		app := apps[0]
		if !opts.DryRun {
			iso := opts.Attach.Isolated || (app.ActivePort == 0 && len(app.Running) > 0 && app.Running[0].Isolated)
			_ = target.SaveAppliedMod(buildAppliedRecord(app.ID, iso, mode, loaded))
		}
		return nil, drv.Watch(ctx, app, target.InjectOptions{
			ScriptPath: loaded.EntryPath,
			Mode:       mode,
			Watch:      true,
			Sidecar:    useSidecar,
			Attach:     opts.Attach,
		})
	}

	results := make([]*target.InjectResult, 0, len(apps))
	for _, app := range apps {
		res, err := drv.Inject(ctx, app, target.InjectOptions{
			ScriptPath: loaded.EntryPath,
			Mode:       mode,
			DryRun:     opts.DryRun,
			Sidecar:    useSidecar,
			Attach:     opts.Attach,
		})
		if err != nil {
			return nil, err
		}
		if !opts.DryRun && res != nil {
			_ = target.SaveAppliedMod(buildAppliedRecord(app.ID, res.Isolated, res.Mode, loaded))
		}
		results = append(results, res)
	}

	return &ApplyResult{
		Mod:          loaded.Manifest.Mod,
		ManifestPath: loaded.ManifestPath,
		EntryPath:    loaded.EntryPath,
		Cached:       loaded.Cached,
		AutoSidecar:  autoSidecar,
		Targets:      results,
	}, nil
}

func buildAppliedRecord(appID string, isolated bool, mode target.InjectMode, loaded *LoadedMod) target.AppliedMod {
	return target.AppliedMod{
		AppID:        appID,
		Isolated:     isolated,
		Mode:         mode,
		ModID:        loaded.Manifest.Mod.ID,
		ModName:      loaded.Manifest.Mod.Name,
		Version:      loaded.Manifest.Mod.Version,
		ManifestPath: loaded.ManifestPath,
		EntryPath:    loaded.EntryPath,
		Source:       loaded.Source,
	}
}

func resolveApplyTargets(ctx context.Context, drv target.Driver, resolve func(context.Context, string) (target.App, error), m Manifest, opts ApplyOptions) ([]target.App, error) {
	if strings.TrimSpace(opts.AppQuery) != "" {
		app, err := resolve(ctx, opts.AppQuery)
		if err != nil {
			return nil, err
		}
		if !m.MatchesApp(app) {
			return nil, fmt.Errorf("mod %q targets %v, not %s", m.Mod.ID, m.Mod.Targets, app.ID)
		}
		return []target.App{app}, nil
	}

	var explicit []string
	for _, t := range m.Mod.Targets {
		if t != "*" {
			explicit = append(explicit, t)
		}
	}

	if len(explicit) > 0 {
		var matched []target.App
		seen := make(map[string]bool)
		for _, q := range explicit {
			app, err := resolve(ctx, q)
			if err != nil || seen[app.ID] {
				continue
			}
			seen[app.ID] = true
			matched = append(matched, app)
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("none of mod %q targets (%s) are installed; specify target app explicitly", m.Mod.ID, strings.Join(explicit, ", "))
		}
		if len(matched) > 1 && (opts.Watch || opts.Attach.Port > 0) {
			return nil, fmt.Errorf("mod %q matched multiple apps; specify one target app when using --watch or --port", m.Mod.ID)
		}
		return matched, nil
	}

	apps, err := drv.Scan(ctx)
	if err != nil {
		return nil, err
	}
	var running []target.App
	for _, a := range apps {
		if len(a.Running) > 0 {
			running = append(running, a)
		}
	}
	if len(running) == 1 {
		return running, nil
	}
	return nil, fmt.Errorf("mod %q targets [*]; specify target app: voodoo apply %s <app>", m.Mod.ID, opts.Source)
}

func resolveLocalManifestPath(src string) (string, error) {
	if st, err := os.Stat(src); err == nil {
		if st.IsDir() {
			return filepath.Join(src, "mod.toml"), nil
		}
		return src, nil
	}
	if isValidModID(src) {
		for _, rec := range target.LoadAppliedMods() {
			if rec.ModID == src && rec.ManifestPath != "" {
				if _, err := os.Stat(rec.ManifestPath); err == nil {
					return rec.ManifestPath, nil
				}
			}
		}
		for _, cand := range []string{
			filepath.Join("mods", src, "mod.toml"),
			filepath.Join(target.DataDir(), "cache", "mods", src, "mod.toml"),
		} {
			if _, err := os.Stat(cand); err == nil {
				return cand, nil
			}
		}
	}
	return "", fmt.Errorf("mod %q not found (pass a mod directory, mod.toml path, https:// URL, or installed mod ID)", src)
}

func loadRemote(ctx context.Context, rawURL string, baseClient *http.Client) (*LoadedMod, error) {
	u, err := url.Parse(rawURL)
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Host == "" {
		return nil, fmt.Errorf("invalid https:// mod URL %q", rawURL)
	}
	if !strings.HasSuffix(strings.ToLower(u.Path), ".toml") {
		u.Path = strings.TrimRight(u.Path, "/") + "/mod.toml"
	}

	var tr http.RoundTripper
	if baseClient != nil {
		tr = baseClient.Transport
	}
	hc := &http.Client{
		Timeout:   15 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("remote mod fetch exceeded max redirects (5)")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.Host == "" {
				return fmt.Errorf("refusing non-https redirect to %q", req.URL.String())
			}
			return nil
		},
	}

	manifestBytes, finalManifestURL, err := fetchBoundedHTTPS(ctx, hc, u.String(), maxManifestBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch mod.toml: %w", err)
	}
	m, err := ParseManifest(manifestBytes)
	if err != nil {
		return nil, err
	}

	entryURL, err := resolveRemoteEntryURL(finalManifestURL, m.Mod.Entry)
	if err != nil {
		return nil, err
	}
	entryBytes, _, err := fetchBoundedHTTPS(ctx, hc, entryURL, maxEntryBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch mod entry %q: %w", m.Mod.Entry, err)
	}
	if len(entryBytes) == 0 {
		return nil, fmt.Errorf("remote mod entry %q is empty", m.Mod.Entry)
	}

	cacheDir := filepath.Join(target.DataDir(), "cache", "mods", m.Mod.ID)
	dstManifest := filepath.Join(cacheDir, "mod.toml")
	dstEntry, err := resolveContainedFile(cacheDir, m.Mod.Entry)
	if err != nil {
		return nil, err
	}
	if err := target.AtomicWriteFile(dstManifest, manifestBytes, 0o600); err != nil {
		return nil, err
	}
	if err := target.AtomicWriteFile(dstEntry, entryBytes, 0o600); err != nil {
		return nil, err
	}

	return &LoadedMod{
		Manifest:     m,
		Dir:          cacheDir,
		ManifestPath: dstManifest,
		EntryPath:    dstEntry,
		Source:       finalManifestURL.String(),
		Cached:       true,
	}, nil
}

func fetchBoundedHTTPS(ctx context.Context, hc *http.Client, rawURL string, capBytes int64) ([]byte, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "voodoo/0.1")

	resp, err := hc.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.Request == nil || resp.Request.URL == nil || !strings.EqualFold(resp.Request.URL.Scheme, "https") {
		return nil, nil, errors.New("final response URL was not https://")
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, capBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if int64(len(body)) > capBytes {
		return nil, nil, fmt.Errorf("response exceeded %d byte safety cap", capBytes)
	}
	return body, resp.Request.URL, nil
}

func resolveRemoteEntryURL(manifestURL *url.URL, entry string) (string, error) {
	rel, err := url.Parse(entry)
	if err != nil || rel.IsAbs() || rel.Host != "" {
		return "", fmt.Errorf("invalid remote entry %q", entry)
	}
	resolved := manifestURL.ResolveReference(rel)
	if !strings.EqualFold(resolved.Scheme, "https") || !strings.EqualFold(resolved.Host, manifestURL.Host) {
		return "", fmt.Errorf("remote entry %q escaped manifest origin", entry)
	}
	baseDir := path.Dir(manifestURL.Path)
	if !strings.HasSuffix(baseDir, "/") {
		baseDir += "/"
	}
	cleanResolved := path.Clean(resolved.Path)
	if !strings.HasPrefix(cleanResolved, baseDir) {
		return "", fmt.Errorf("remote entry %q escaped manifest directory", entry)
	}
	return resolved.String(), nil
}

func validateEntryPath(entry string) (string, error) {
	raw := strings.TrimSpace(entry)
	if raw == "" || strings.ContainsAny(raw, `\:?*`) || strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) || filepath.VolumeName(raw) != "" {
		return "", errors.New("must be a relative path inside the mod directory")
	}
	for _, seg := range strings.Split(raw, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return "", errors.New("path segments cannot be empty or traverse parent directories")
		}
	}
	clean := path.Clean(raw)
	if !strings.HasSuffix(strings.ToLower(clean), ".js") {
		return "", errors.New("entry must be a .js file")
	}
	return clean, nil
}

func resolveContainedFile(baseDir, relSlash string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", err
	}
	targetPath := filepath.Join(absBase, filepath.FromSlash(relSlash))
	rel, err := filepath.Rel(absBase, targetPath)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("entry %q escapes mod directory %s", relSlash, absBase)
	}
	if realBase, bErr := filepath.EvalSymlinks(absBase); bErr == nil {
		if realTarget, tErr := filepath.EvalSymlinks(targetPath); tErr == nil {
			realRel, rErr := filepath.Rel(realBase, realTarget)
			if rErr != nil || realRel == "." || strings.HasPrefix(realRel, "..") || filepath.IsAbs(realRel) {
				return "", fmt.Errorf("entry symlink %q escapes mod directory %s", relSlash, absBase)
			}
		}
	}
	return targetPath, nil
}

func nonEmptyTrimmed(in []string) []string {
	var out []string
	for _, s := range in {
		if t := strings.TrimSpace(s); t != "" {
			out = append(out, t)
		}
	}
	return out
}

func isValidModID(id string) bool {
	if len(id) == 0 || len(id) > 64 || id == "." || id == ".." {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
		if i == 0 && !isAlnum {
			return false
		}
		if !isAlnum && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func normalizeTargetName(s string) string {
	t := strings.ToLower(strings.TrimSpace(s))
	if t == "vscode" || t == "vs-code" {
		return "code"
	}
	return t
}
