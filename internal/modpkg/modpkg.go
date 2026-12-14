package modpkg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/runtime"
	"voodoo/internal/sandbox"
	"voodoo/internal/target"
)

const (
	maxManifestBytes = 64 * 1024
	maxEntryBytes    = 2 * 1024 * 1024
)

type ModMeta = runtime.ModMeta
type Anchors = runtime.Anchors
type Manifest = runtime.Manifest

type LoadedMod struct {
	Manifest     Manifest
	Dir          string
	ManifestPath string
	EntryPath    string
	Source       string
	Cached       bool
}

type ApplyOptions struct {
	SourceHWND   uintptr
	Lock         bool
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
	if len(data) > maxManifestBytes {
		return Manifest{}, fmt.Errorf("mod.toml exceeds %d byte manifest cap", maxManifestBytes)
	}
	raw, err := ParseTOML(data)
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	for k, v := range raw {
		if name, ok := strings.CutPrefix(k, "intercept."); ok {
			if len(m.Intercepts) >= 64 {
				return Manifest{}, errors.New("mod.toml: too many intercept rules (max 64)")
			}
			rule, err := parseIntercept(name, v)
			if err != nil {
				return Manifest{}, fmt.Errorf("mod.toml: [%s]: %w", k, err)
			}
			m.Intercepts = append(m.Intercepts, rule)
		} else if k != "mod" && k != "anchors" {
			if err := decodeSection(&m, k, v); err != nil {
				return Manifest{}, fmt.Errorf("mod.toml: [%s]: %w", k, err)
			}
		}
	}

	modTbl, ok := raw["mod"].(map[string]any)
	if !ok {
		return Manifest{}, errors.New("mod.toml: missing [mod] section")
	}

	slices.SortFunc(m.Intercepts, func(a, b target.Intercept) int { return strings.Compare(a.Name, b.Name) })
	strFields := map[string]*string{
		"id": &m.Mod.ID, "name": &m.Mod.Name, "version": &m.Mod.Version,
		"description": &m.Mod.Description, "entry": &m.Mod.Entry,
	}
	sliceFields := map[string]*[]string{"targets": &m.Mod.Targets, "capabilities": &m.Mod.Capabilities}
	for k, v := range modTbl {
		if k == "schema" || k == "priority" {
			n, valid := v.(int64)
			if !valid || n < -1<<31 || n > 1<<31-1 || (k == "schema" && n != 3) {
				return Manifest{}, fmt.Errorf("mod.toml: invalid mod.%s", k)
			}
			if k == "schema" {
				m.Mod.Schema = int(n)
			} else {
				m.Mod.Priority = int32(n)
			}
		} else if dst := strFields[k]; dst != nil {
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

	_, hasPriority := modTbl["priority"]
	if m.Mod.Schema != 3 && (hasPriority || len(m.Rules) > 0 || len(m.Drivers) > 0 || m.Expose != nil || m.Layer != nil || m.Lock != nil) {
		return Manifest{}, errors.New("mod.toml: v0.3 fields require mod.schema = 3")
	}
	slices.SortFunc(m.Rules, func(a, b runtime.Rule) int { return strings.Compare(a.Name, b.Name) })
	slices.SortFunc(m.Drivers, func(a, b runtime.DriverSpec) int { return strings.Compare(a.Name, b.Name) })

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
	if m.Mod.Entry == "" && (m.Mod.Schema != 3 || (len(m.Rules) == 0 && len(m.Drivers) == 0 && m.Expose == nil && m.Layer == nil && len(m.Intercepts) == 0)) {
		m.Mod.Entry = "mod.js"
	}
	if m.Mod.Entry != "" {
		cleanEntry, err := validateEntryPath(m.Mod.Entry)
		if err != nil {
			return Manifest{}, fmt.Errorf("mod.toml: invalid mod.entry %q: %w", m.Mod.Entry, err)
		}
		m.Mod.Entry = cleanEntry
	}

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
		if !seenCap[c] {
			seenCap[c] = true
			caps = append(caps, c)
		}
	}
	if _, err := sandbox.NewGate(m.Mod.Schema, caps); err != nil {
		return Manifest{}, fmt.Errorf("mod.toml: %w", err)
	}
	m.Mod.Capabilities = caps
	return m, nil
}

func parseIntercept(name string, section any) (target.Intercept, error) {
	r := target.Intercept{Name: name}
	tbl, ok := section.(map[string]any)
	if !ok || !isValidModID(name) {
		return r, errors.New("invalid intercept section")
	}
	fields := map[string]*string{"url": &r.URL, "resource_type": &r.ResourceType, "stage": &r.Stage, "replace_from": &r.ReplaceFrom, "replace_to": &r.ReplaceTo, "body_file": &r.BodyFile, "content_type": &r.ContentType, "sandbox": &r.Sandbox}
	for k, v := range tbl {
		if k == "regex" {
			if r.Regex, ok = v.(bool); !ok {
				return r, errors.New("regex must be a boolean")
			}
			continue
		}
		val, ok := v.(string)
		if !ok {
			return r, fmt.Errorf("%s must be a string", k)
		}
		if k == "body" {
			r.Body = []byte(val)
			continue
		}
		if fields[k] == nil {
			return r, fmt.Errorf("unknown key %q", k)
		}
		if (k == "replace_from" || k == "body_file") && val == "" {
			return r, fmt.Errorf("empty %s", k)
		}
		*fields[k] = val
	}
	if r.BodyFile != "" && (r.Body != nil || r.BodyFile == "." || !filepath.IsLocal(r.BodyFile) || strings.ContainsAny(r.BodyFile, "\\:\x00") || !fs.ValidPath(r.BodyFile)) {
		return r, errors.New("body_file must be a relative path inside the mod and cannot be combined with body")
	}
	if r.Stage == "" {
		if r.ReplaceFrom != "" {
			r.Stage = "Response"
		} else {
			r.Stage = "Request"
		}
	}
	if r.ContentType == "" && r.Stage == "Request" {
		r.ContentType = "application/json"
	}
	_, _, err := r.Compile()
	return r, err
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
	manifestInfo, err := os.Lstat(absManifest)
	if err != nil || !manifestInfo.Mode().IsRegular() {
		return nil, errors.New("mod manifest must be a regular file")
	}
	f, err := os.Open(absManifest)
	if err != nil {
		return nil, err
	}
	if actual, err := f.Stat(); err != nil || !os.SameFile(manifestInfo, actual) {
		f.Close()
		return nil, errors.New("mod manifest changed while opening")
	}
	raw, err := io.ReadAll(io.LimitReader(f, maxManifestBytes+1))
	f.Close()
	if err != nil {
		return nil, err
	}
	m, err := ParseManifest(raw)
	if err != nil {
		return nil, err
	}

	dir := filepath.Dir(absManifest)
	total := 0
	for _, r := range m.Intercepts {
		total += len(r.Body)
	}
	checkedCache := false
	for i := range m.Intercepts {
		r := &m.Intercepts[i]
		if r.BodyFile == "" {
			continue
		}
		if !checkedCache {
			root := filepath.Join(target.DataDir(), "cache", "mods")
			realRoot, _ := filepath.EvalSymlinks(root)
			realPath, err := filepath.EvalSymlinks(absManifest)
			if err != nil || under(root, absManifest) || (realRoot != "" && under(realRoot, realPath)) {
				return nil, errors.New("cached mods cannot use local body_file")
			}
			checkedCache = true
		}
		f, err := os.OpenInRoot(dir, filepath.FromSlash(r.BodyFile))
		if err != nil {
			return nil, fmt.Errorf("body_file: %w", err)
		}
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() > int64(target.MaxInterceptBody-total) {
			f.Close()
			return nil, errors.New("body_file must be regular; total mock bodies limited to 10 MiB")
		}
		r.Body, err = io.ReadAll(io.LimitReader(f, int64(target.MaxInterceptBody-total)+1))
		f.Close()
		if err != nil {
			return nil, err
		}
		total += len(r.Body)
		if total > target.MaxInterceptBody {
			return nil, errors.New("mock bodies exceed 10 MiB")
		}
	}
	if m.Mod.Entry == "" {
		return &LoadedMod{Manifest: m, Dir: dir, ManifestPath: absManifest, Source: absManifest}, nil
	}
	entryPath, err := resolveContainedFile(dir, m.Mod.Entry)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(entryPath)
	if err != nil {
		return nil, fmt.Errorf("missing mod entry %s: %w", entryPath, err)
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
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

func under(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

func Apply(ctx context.Context, drv target.Driver, resolve func(context.Context, string) (target.App, error), opts ApplyOptions) (*ApplyResult, error) {
	loaded, err := Load(ctx, opts.Source, opts.HTTPClient)
	if err != nil {
		return nil, err
	}
	if err := loaded.Validate(opts.Lock); err != nil {
		return nil, err
	}
	if opts.SourceHWND != 0 && !slices.ContainsFunc(loaded.Manifest.Rules, func(r runtime.Rule) bool { return r.Action == "graft.attach" }) {
		return nil, errors.New("--source requires a graft.attach rule")
	}
	if opts.Watch && (opts.Lock || loaded.Manifest.Lock != nil && loaded.Manifest.Lock.Required) {
		return nil, errors.New("locked packages cannot hot-reload unverified files")
	}
	if loaded.Manifest.Mod.Schema == 3 && (opts.Watch || opts.Mode == target.ModeAsar) {
		return nil, errors.New("schema 3 requires the live CDP mod stack")
	}
	apps, err := resolveApplyTargets(ctx, drv, resolve, loaded.Manifest, opts)
	if err != nil {
		return nil, err
	}

	inject := target.InjectOptions{
		SourceHWND: opts.SourceHWND,
		ScriptPath: loaded.EntryPath, Intercepts: loaded.Manifest.Intercepts,
		Mode: opts.Mode, DryRun: opts.DryRun, Watch: opts.Watch && !opts.DryRun, Attach: opts.Attach,
	}
	if inject.Mode == "" {
		inject.Mode = target.ModeCDP
	}

	if inject.Mode != target.ModeCDP && (inject.Watch || len(inject.Intercepts) != 0) {
		return nil, errors.New("watch and intercepts require live CDP")
	}
	if inject.Watch && len(apps) != 1 {
		return nil, errors.New("--watch requires a single target app")
	}

	sandbox := slices.ContainsFunc(inject.Intercepts, func(r target.Intercept) bool { return r.Sandbox != "" })
	autoSidecar := false
	results := make([]*target.InjectResult, 0, len(apps))
	for _, app := range apps {
		// In browser tabs state, rooms and bus are origin-local. Only sandbox calls need Go.
		inject.Sidecar = opts.ForceSidecar || sandbox || (app.Kind != target.KindChromium && loaded.Manifest.NeedsSidecar())
		autoSidecar = autoSidecar || (!opts.ForceSidecar && inject.Sidecar)
		if inject.Watch {
			iso := opts.Attach.Isolated || app.RequiresIsolation() || (app.ActivePort == 0 && len(app.Running) > 0 && app.Running[0].Isolated)
			if err := target.SaveAppliedMod(AppliedRecord(app.ID, iso, inject.Mode, loaded)); err != nil {
				return nil, err
			}
			return nil, drv.Watch(ctx, app, inject)
		}
		if inject.Mode == target.ModeCDP {
			record := AppliedRecord(app.ID, false, inject.Mode, loaded)
			inject.Mod = &record
			inject.Locked = opts.Lock
		}
		res, err := drv.Inject(ctx, app, inject)
		if err != nil {
			return nil, err
		}
		if !opts.DryRun && res != nil && !res.Managed {
			if err := target.SaveAppliedMod(AppliedRecord(app.ID, res.Isolated, res.Mode, loaded)); err != nil {
				return nil, fmt.Errorf("injected into %s but could not record mod: %w", app.ID, err)
			}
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

func AppliedRecord(appID string, isolated bool, mode target.InjectMode, loaded *LoadedMod) target.AppliedMod {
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
	if err != nil || !strings.EqualFold(u.Scheme, "https") || u.Hostname() == "" || u.User != nil {
		return nil, errors.New("invalid https:// mod URL or embedded credentials")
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
			if !strings.EqualFold(req.URL.Scheme, "https") || req.URL.Hostname() == "" || req.URL.User != nil {
				return errors.New("refusing unsafe mod redirect")
			}
			req.Header.Del("Referer")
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

	if m.Mod.Schema == 3 {
		return nil, errors.New("download and review schema 3 packages locally before running host rules")
	}
	for _, r := range m.Intercepts {
		if r.BodyFile != "" {
			return nil, errors.New("remote mods cannot use local body_file")
		}
	}
	entryURL, err := resolveRemoteEntryURL(finalManifestURL, m.Mod.Entry)
	if err != nil {
		return nil, err
	}
	// The entry must remain in the reviewed manifest directory across redirects.
	check := hc.CheckRedirect
	hc.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if err := check(req, via); err != nil {
			return err
		}
		if !withinManifest(finalManifestURL, req.URL) {
			return errors.New("entry redirect escaped manifest directory")
		}
		return nil
	}
	entryBytes, _, err := fetchBoundedHTTPS(ctx, hc, entryURL, maxEntryBytes)
	if err != nil {
		return nil, fmt.Errorf("fetch mod entry %q: %w", m.Mod.Entry, err)
	}
	if len(entryBytes) == 0 {
		return nil, fmt.Errorf("remote mod entry %q is empty", m.Mod.Entry)
	}

	cache := filepath.Join("cache", "mods", m.Mod.ID)
	cacheDir := filepath.Join(target.DataDir(), cache)
	dstManifest := filepath.Join(cacheDir, "mod.toml")
	dstEntry, err := resolveContainedFile(cacheDir, m.Mod.Entry)
	if err != nil {
		return nil, err
	}
	dir, err := target.OpenPrivateDir(target.DataDir(), cache, true)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entryDir, err := target.OpenPrivateDir(target.DataDir(), filepath.Join(cache, filepath.Dir(filepath.FromSlash(m.Mod.Entry))), true)
	if err != nil {
		return nil, err
	}
	defer entryDir.Close()
	if err := target.WritePrivate(entryDir, filepath.Base(dstEntry), entryBytes); err != nil {
		return nil, err
	}
	if err := target.WritePrivate(dir, "mod.toml", manifestBytes); err != nil {
		return nil, err
	}
	// Applied records persist Source. Discard signed download URLs.
	source := *finalManifestURL
	source.RawQuery, source.Fragment, source.ForceQuery = "", "", false

	return &LoadedMod{
		Manifest:     m,
		Dir:          cacheDir,
		ManifestPath: dstManifest,
		EntryPath:    dstEntry,
		Source:       source.String(),
		Cached:       true,
	}, nil
}

func fetchBoundedHTTPS(ctx context.Context, hc *http.Client, rawURL string, capBytes int64) ([]byte, *url.URL, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "voodoo/0.2")

	resp, err := hc.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, nil, ctx.Err()
		}
		return nil, nil, errors.New("HTTPS download failed, check the server, certificate and redirect destination")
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
	if !withinManifest(manifestURL, resolved) || strings.Contains(entry, "%") {
		return "", fmt.Errorf("remote entry %q escaped manifest directory", entry)
	}
	return resolved.String(), nil
}

func withinManifest(manifest, entry *url.URL) bool {
	base := strings.TrimSuffix(path.Dir(manifest.Path), "/") + "/"
	return entry.Scheme == "https" && entry.User == nil && strings.EqualFold(entry.Host, manifest.Host) &&
		!strings.ContainsAny(entry.Path, "\\\x00") && strings.HasPrefix(path.Clean(entry.Path), base)
}

func validateEntryPath(entry string) (string, error) {
	raw := strings.TrimSpace(entry)
	if raw == "" || strings.ContainsAny(raw, "\\:?*#\x00\r\n") || !filepath.IsLocal(raw) {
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

func (l *LoadedMod) Validate(locked bool) error {
	return l.validate(locked, "")
}

func (l *LoadedMod) validate(locked bool, manifestSHA256 string) error {
	manifest := l.Manifest
	if _, err := cdp.BinaryRules(&manifest, nil); err != nil {
		return err
	}
	if err := runtime.Validate(manifest); err != nil {
		return err
	}
	if l.Manifest.Mod.Schema == 3 {
		if manifest.Layer != nil && !manifest.Layer.ClickThrough {
			return errors.New("package overlays must be click-through")
		}
		if manifest.Layer == nil && slices.ContainsFunc(manifest.Rules, func(r runtime.Rule) bool { return r.Action == "graft.attach" }) {
			return errors.New("graft requires a package layer")
		}
		cache := filepath.Join(target.DataDir(), "cache", "mods")
		real, _ := filepath.EvalSymlinks(l.ManifestPath)
		root, _ := filepath.EvalSymlinks(cache)
		if l.Cached || under(cache, l.ManifestPath) || root != "" && under(root, real) {
			return errors.New("schema 3 host actions require a local mod package")
		}
	}
	if locked || l.Manifest.Lock != nil && l.Manifest.Lock.Required {
		return runtime.VerifyManifestLock(l.Dir, manifestSHA256)
	}
	return nil
}
