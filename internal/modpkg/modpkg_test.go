package modpkg

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"voodoo/internal/target"
)

type stubDriver struct {
	apps       []target.App
	inspectRes *target.InspectResult
	evalRes    *target.EvalResult
	lastInject target.InjectOptions
	injectErr  error
}

func (s *stubDriver) Name() string { return "stub" }
func (s *stubDriver) Scan(context.Context) ([]target.App, error) {
	return s.apps, nil
}
func (s *stubDriver) Attach(_ context.Context, app target.App, opts target.AttachOptions) (*target.AttachResult, error) {
	return &target.AttachResult{AppID: app.ID, Port: 9222, Isolated: opts.Isolated}, nil
}
func (s *stubDriver) Inject(_ context.Context, app target.App, opts target.InjectOptions) (*target.InjectResult, error) {
	s.lastInject = opts
	if s.injectErr != nil {
		return nil, s.injectErr
	}
	return &target.InjectResult{
		AppID:      app.ID,
		Mode:       opts.Mode,
		Isolated:   opts.Attach.Isolated,
		ScriptPath: opts.ScriptPath,
		Port:       9222,
	}, nil
}
func (s *stubDriver) Watch(context.Context, target.App, target.InjectOptions) error { return nil }
func (s *stubDriver) Undo(_ context.Context, app target.App, opts target.UndoOptions) (*target.UndoResult, error) {
	return &target.UndoResult{AppID: app.ID, Isolated: opts.Isolated, CDPRestoredPages: 1}, nil
}
func (s *stubDriver) Inspect(_ context.Context, app target.App, _ target.InspectOptions) (*target.InspectResult, error) {
	if s.inspectRes != nil {
		return s.inspectRes, nil
	}
	return &target.InspectResult{AppID: app.ID, Port: 9222}, nil
}
func (s *stubDriver) Eval(_ context.Context, app target.App, _ target.EvalOptions) (*target.EvalResult, error) {
	if s.evalRes != nil {
		return s.evalRes, nil
	}
	return &target.EvalResult{AppID: app.ID, Port: 9222, Type: "array", Value: json.RawMessage("[]")}, nil
}

func TestParseTOML(t *testing.T) {
	src := "\xEF\xBB\xBF# header comment\n" +
		"enabled = true\n" +
		"[mod]\n" +
		"id = \"demo-mod\"\n" +
		"name = 'Literal \\\\ Name'\n" +
		"targets = [\n" +
		"  \"discord\", # inline comment\n" +
		"  'obsidian',\n" +
		"]\n" +
		"[anchors]\n" +
		"selectors = [\"#app-mount\", \".main\"]\n"

	parsed, err := ParseTOML([]byte(src))
	if err != nil {
		t.Fatalf("ParseTOML failed: %v", err)
	}
	if parsed["enabled"] != true {
		t.Fatalf("enabled = %#v, want true", parsed["enabled"])
	}
	mod := parsed["mod"].(map[string]any)
	if mod["id"] != "demo-mod" || mod["name"] != `Literal \\ Name` {
		t.Fatalf("unexpected mod section: %#v", mod)
	}
	targets := mod["targets"].([]string)
	if len(targets) != 2 || targets[0] != "discord" || targets[1] != "obsidian" {
		t.Fatalf("unexpected targets: %#v", targets)
	}

	if _, err := ParseTOML([]byte("[mod]\nid = \"ok\"\nbad = nope\n")); err == nil || !strings.Contains(err.Error(), "line 3:") {
		t.Fatalf("expected line-numbered error, got %v", err)
	}
}

func TestManifestValidationAndCapabilities(t *testing.T) {
	mNet, err := ParseManifest([]byte("[mod]\nid = \"shield\"\ntargets = [\"discord\"]\ncapabilities = [\"net\"]\n"))
	if err != nil {
		t.Fatalf("ParseManifest net failed: %v", err)
	}
	if mNet.NeedsSidecar() {
		t.Fatalf("pure [\"net\"] mod must not auto-enable sidecar")
	}

	for _, capName := range []string{"sidecar", "room", "bus", "state", "relay"} {
		m, err := ParseManifest([]byte("[mod]\nid = \"x\"\ncapabilities = [\"" + capName + "\"]\n"))
		if err != nil {
			t.Fatalf("ParseManifest %s failed: %v", capName, err)
		}
		if !m.NeedsSidecar() {
			t.Fatalf("capability %q must enable sidecar", capName)
		}
	}

	for _, bad := range []string{
		"[mod]\nid = \"../evil\"\n",
		"[mod]\nid = \"ok\"\nentry = \"../escape.js\"\n",
		"[mod]\nid = \"ok\"\nentry = \"/abs.js\"\n",
		"[mod]\nid = \"ok\"\ncapabilities = [\"exec\"]\n",
	} {
		if _, err := ParseManifest([]byte(bad)); err == nil {
			t.Fatalf("expected validation error for:\n%s", bad)
		}
	}
}

func isolateStateDir(t *testing.T) {
	t.Helper()
	dir := t.TempDir()
	for _, key := range []string{"HOME", "XDG_CONFIG_HOME", "APPDATA", "LOCALAPPDATA"} {
		t.Setenv(key, dir)
	}
}

func TestLoadLocalTraversalAndApplySidecarFlag(t *testing.T) {
	isolateStateDir(t)

	root := t.TempDir()
	outside := filepath.Join(root, "secret.js")
	if err := os.WriteFile(outside, []byte("console.log('secret');"), 0o644); err != nil {
		t.Fatal(err)
	}
	modDir := filepath.Join(root, "my-mod")
	if err := os.MkdirAll(modDir, 0o755); err != nil {
		t.Fatal(err)
	}
	tomlBody := "[mod]\nid = \"my-mod\"\ntargets = [\"discord\"]\ncapabilities = [\"net\"]\n"
	if err := os.WriteFile(filepath.Join(modDir, "mod.toml"), []byte(tomlBody), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "mod.js"), []byte("voodoo.style('body{}');"), 0o644); err != nil {
		t.Fatal(err)
	}

	drv := &stubDriver{
		apps: []target.App{{ID: "discord", Name: "Discord"}},
	}
	resolve := func(_ context.Context, q string) (target.App, error) {
		for _, a := range drv.apps {
			if a.ID == q {
				return a, nil
			}
		}
		return target.App{}, os.ErrNotExist
	}

	res, err := Apply(context.Background(), drv, resolve, ApplyOptions{
		Source: modDir,
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if drv.lastInject.Sidecar || res.AutoSidecar {
		t.Fatalf("pure net mod should not enable sidecar")
	}

	applied := target.LoadAppliedMods()
	if rec, ok := applied["discord"]; !ok || rec.ModID != "my-mod" {
		t.Fatalf("applied.json missing record: %#v", applied)
	}
}

func TestRemoteHTTPSFetchAndGuards(t *testing.T) {
	isolateStateDir(t)

	var httpDownURL string
	httpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("[mod]\nid = \"downgraded\"\n"))
	}))
	defer httpSrv.Close()
	httpDownURL = httpSrv.URL + "/mod.toml"

	tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/good/mod.toml":
			_, _ = w.Write([]byte("[mod]\nid = \"remote-demo\"\nentry = \"sub/main.js\"\ncapabilities = [\"room\"]\n"))
		case "/good/sub/main.js":
			_, _ = w.Write([]byte("voodoo.room('party');"))
		case "/redirect-http/mod.toml":
			http.Redirect(w, r, httpDownURL, http.StatusFound)
		case "/huge/mod.toml":
			_, _ = w.Write(make([]byte, maxManifestBytes+16))
		case "/bigentry/mod.toml":
			_, _ = w.Write([]byte("[mod]\nid = \"big\"\nentry = \"big.js\"\n"))
		case "/bigentry/big.js":
			_, _ = w.Write(make([]byte, maxEntryBytes+16))
		default:
			http.NotFound(w, r)
		}
	}))
	defer tlsSrv.Close()

	if _, err := Load(context.Background(), httpSrv.URL+"/mod.toml", nil); err == nil {
		t.Fatalf("expected error rejecting http:// source")
	}

	loaded, err := Load(context.Background(), tlsSrv.URL+"/good", tlsSrv.Client())
	if err != nil {
		t.Fatalf("HTTPS Load failed: %v", err)
	}
	if !loaded.Cached || loaded.Manifest.Mod.ID != "remote-demo" {
		t.Fatalf("unexpected remote load result: %#v", loaded)
	}
	if _, err := os.Stat(loaded.EntryPath); err != nil {
		t.Fatalf("cached entry missing: %v", err)
	}

	if _, err := Load(context.Background(), tlsSrv.URL+"/redirect-http/mod.toml", tlsSrv.Client()); err == nil {
		t.Fatalf("expected error on https->http redirect downgrade")
	}
	if _, err := Load(context.Background(), tlsSrv.URL+"/huge/mod.toml", tlsSrv.Client()); err == nil {
		t.Fatalf("expected manifest size cap error")
	}
	if _, err := Load(context.Background(), tlsSrv.URL+"/bigentry/mod.toml", tlsSrv.Client()); err == nil {
		t.Fatalf("expected entry size cap error")
	}
}

func TestHealHealthyAndBroken(t *testing.T) {
	isolateStateDir(t)

	modDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(modDir, "mod.toml"), []byte("[mod]\nid = \"probe-mod\"\ntargets = [\"discord\"]\n[anchors]\nselectors = [\"#app-mount\"]\nglobals = [\"webpackChunkdiscord_app\"]\nbridges = [\"DiscordNative\"]\n"), 0o644)
	_ = os.WriteFile(filepath.Join(modDir, "mod.js"), []byte("console.log('hi');"), 0o644)

	healthyChecks, _ := json.Marshal([]AnchorCheck{
		{Kind: "selector", Target: "#app-mount", OK: true, Detail: "matched 1"},
		{Kind: "global", Target: "webpackChunkdiscord_app", OK: true, Detail: "present (array)"},
		{Kind: "bridge", Target: "DiscordNative", OK: true, Detail: "present (12 keys)"},
	})
	drv := &stubDriver{
		apps: []target.App{{ID: "discord", Name: "Discord"}},
		inspectRes: &target.InspectResult{
			AppID: "discord",
			Port:  9222,
			Page:  target.CDPTarget{Title: "Discord", URL: "https://discord.com/app"},
			Runtime: &target.RuntimeSummary{
				Voodoo:  &target.VoodooState{Active: true, Script: "mod.js"},
				Bridges: []target.BridgeInfo{{Name: "DiscordNative", Frozen: true}},
			},
			Console: &target.ConsoleSummary{},
		},
		evalRes: &target.EvalResult{AppID: "discord", Type: "array", Value: healthyChecks},
	}
	resolve := func(_ context.Context, _ string) (target.App, error) { return drv.apps[0], nil }

	rep, err := Heal(context.Background(), drv, resolve, HealOptions{Source: modDir, Duration: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("Heal healthy failed: %v", err)
	}
	if rep.Status != "healthy" || rep.MissingCount != 0 {
		t.Fatalf("expected healthy report, got %#v", rep)
	}

	brokenChecks, _ := json.Marshal([]AnchorCheck{
		{Kind: "selector", Target: "#app-mount", OK: false, Detail: "matched 0 elements", Candidates: []string{"#app-root"}},
		{Kind: "bridge", Target: "DiscordBridge", OK: false, Detail: "missing"},
	})
	drv.evalRes = &target.EvalResult{AppID: "discord", Type: "array", Value: brokenChecks}
	drv.inspectRes.Console = &target.ConsoleSummary{
		Entries: []target.ConsoleEntry{{Level: "exception", Text: "TypeError: x is null", Source: "voodoo://mod.js:4"}},
	}

	rep2, err := Heal(context.Background(), drv, resolve, HealOptions{Source: modDir, Duration: 10 * time.Millisecond})
	if err != nil {
		t.Fatalf("Heal broken failed: %v", err)
	}
	if rep2.Status != "broken" || rep2.MissingCount != 2 || len(rep2.Exceptions) != 1 {
		t.Fatalf("expected broken report, got %#v", rep2)
	}
	if !strings.Contains(rep2.RepairPrompt, "#app-root") || !strings.Contains(rep2.RepairPrompt, "DiscordNative") {
		t.Fatalf("expected candidates in repair prompt:\n%s", rep2.RepairPrompt)
	}
}

func TestShowcaseModsNoInnerHTML(t *testing.T) {
	modsRoot := filepath.Join("..", "..", "mods")
	entries, err := os.ReadDir(modsRoot)
	if err != nil {
		t.Fatalf("read mods dir: %v", err)
	}
	node, _ := exec.LookPath("node")
	want := map[string]bool{
		"cursor-party": true, "discord-obsidian-fusion": true, "telemetry-shield": true,
		"time-sandbox": true, "obsidian-live-coop": true, "canvas-companion": true,
		"cross-app-graft": true, "live-api-bridge": true, "multiverse-sandbox": true,
	}
	for _, ent := range entries {
		if !ent.IsDir() {
			continue
		}
		loaded, err := Load(context.Background(), filepath.Join(modsRoot, ent.Name()), nil)
		if err != nil {
			t.Fatalf("showcase mod %s failed Load: %v", ent.Name(), err)
		}
		if err := loaded.Validate(false); err != nil {
			t.Fatalf("validate %s: %v", ent.Name(), err)
		}
		if loaded.Manifest.Mod.ID != ent.Name() {
			t.Errorf("expected matching ID in %s", loaded.ManifestPath)
		}
		delete(want, ent.Name())
		if loaded.Manifest.Mod.Schema == 3 && loaded.EntryPath == "" && len(loaded.Manifest.Rules) > 0 {
			continue
		}
		if len(loaded.Manifest.Anchors.Selectors) == 0 {
			t.Errorf("expected selector anchors in %s", loaded.ManifestPath)
		}
		rawJS, err := os.ReadFile(loaded.EntryPath)
		if err != nil {
			t.Fatalf("read %s: %v", loaded.EntryPath, err)
		}
		lower := strings.ToLower(string(rawJS))
		for _, banned := range []string{"innerhtml", "outerhtml", "insertadjacenthtml"} {
			if strings.Contains(lower, banned) {
				t.Fatalf("showcase mod %s contains banned %q", ent.Name(), banned)
			}
		}
		if node != "" {
			cmd := exec.Command(node, "-e", "new (async()=>{}).constructor('voodoo', require('fs').readFileSync(0, 'utf8'))")
			cmd.Stdin = bytes.NewReader(rawJS)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s: %v: %s", loaded.EntryPath, err, output)
			}
		}
		lines := bytes.Count(bytes.TrimSuffix(rawJS, []byte("\n")), []byte("\n")) + 1
		if lines > 200 {
			t.Fatalf("showcase mod %s exceeds 200 LOC (%d lines)", ent.Name(), lines)
		}
	}
	if len(want) > 0 {
		t.Errorf("missing showcase mods: %v", want)
	}
}

func TestDeepReferenceScopeAndAmbiguity(t *testing.T) {
	var ref Reference
	a := Anchors{Selectors: []string{"#old"}, Globals: []string{"cart.sum"}}
	raw := json.RawMessage(`{"nodes":[{"id":"o","role":"button","name":"Pay"}],"selectors":{"#old":"o"},"functions":{"cart.sum":"function(x){return x.n*2+1}"}}`)
	var failure error
	eval := func(context.Context, string) (json.RawMessage, error) { return raw, failure }
	ctx := t.Context()
	if err := ref.Compare(ctx, eval, a, []AnchorCheck{{OK: true}}); err != nil {
		t.Fatal(err)
	}
	raw = json.RawMessage(`{"nodes":[{"id":"n","role":"button","name":"Pay"}],"names":{"n":"#new"},"functions":{"cart.s":"function(y){return y.n*2+1}","other.s":"function(z){return z.n*2+1}"}}`)
	checks := []AnchorCheck{{Kind: "selector", Target: "#old", Candidates: []string{"#prior", "#new"}}, {Kind: "global", Target: "cart.sum"}, {Kind: "selector", Target: "#absent"}, {OK: true}}
	if err := ref.Compare(ctx, eval, a, checks); err != nil || !slices.Equal(checks[0].Candidates, []string{"#new", "#prior"}) || checks[1].Structural != "cart.s" || checks[2].Detail == "" || checks[3].Detail != "" {
		t.Fatal(checks, err)
	}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	if err := ref.Compare(canceled, eval, a, checks); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	raw = json.RawMessage("{")
	if ref.Compare(ctx, eval, a, checks) == nil || ref.Compare(ctx, eval, Anchors{Bridges: make([]string, 129)}, checks) == nil {
		t.Fatal("unbounded comparison")
	}
	failure = os.ErrClosed
	if err := ref.Compare(ctx, eval, a, checks); !errors.Is(err, failure) {
		t.Fatal(err)
	}
}

func TestResolveAndHealOnlyUnambiguousApplications(t *testing.T) {
	ctx, dir := t.Context(), t.TempDir()
	isolateStateDir(t)
	path := filepath.Join(dir, "mod.toml")
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "[mod]\nid='isolated-demo'")
	entry := filepath.Join(dir, "mod.js")
	for _, src := range []string{"", dir, filepath.Join(dir, "absent.toml")} {
		if _, err := Load(ctx, src, nil); err == nil {
			t.Fatal("loaded missing entry")
		}
	}
	write(entry, "")
	if _, err := Load(ctx, dir, nil); err == nil {
		t.Fatal("empty entry")
	}
	if err := os.Truncate(entry, maxEntryBytes+1); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(ctx, dir, nil); err == nil {
		t.Fatal("oversized entry")
	}
	write(entry, "void 0")
	d := &stubDriver{apps: []target.App{{ID: "one"}, {ID: "two"}}}
	resolve := func(_ context.Context, id string) (target.App, error) {
		for _, app := range d.apps {
			if app.ID == id {
				return app, nil
			}
		}
		return target.App{}, os.ErrNotExist
	}
	heal := func(src, app string) (string, bool, error) {
		_, id, attach, err := resolveHealInputs(ctx, d, HealOptions{Source: src, AppQuery: app})
		return id, attach.Isolated, err
	}
	if _, _, err := heal(dir, ""); err == nil {
		t.Fatal("no running target")
	}
	if _, err := Apply(ctx, d, resolve, ApplyOptions{Source: dir}); err == nil {
		t.Fatal("ambiguous apply")
	}
	d.apps[0].Running = []target.ProcInfo{{PID: 23}}
	if id, _, err := heal(dir, ""); err != nil || id != "one" {
		t.Fatal(id, err)
	}
	res, err := Apply(ctx, d, resolve, ApplyOptions{Source: dir, Attach: target.AttachOptions{Isolated: true}})
	if err != nil || len(res.Targets) != 1 || res.Targets[0].AppID != "one" {
		t.Fatal(res, err)
	}
	for _, app := range []string{"", "one"} {
		if id, iso, err := heal("isolated-demo", app); err != nil || id != "one" || !iso {
			t.Fatal(id, iso, err)
		}
	}
	write(path, "[mod]\nid='scoped'\ntargets=['one','one','missing']")
	for _, o := range []ApplyOptions{{AppQuery: "two"}, {AppQuery: "absent"}, {Lock: true}, {SourceHWND: 1}, {Watch: true, Mode: target.ModeAsar}} {
		o.Source = dir
		if _, err := Apply(ctx, d, resolve, o); err == nil {
			t.Fatal("accepted", o)
		}
	}
	d.injectErr = os.ErrPermission
	if _, err := Apply(ctx, d, resolve, ApplyOptions{Source: dir, AppQuery: "one"}); !errors.Is(err, os.ErrPermission) {
		t.Fatal(err)
	}
	if _, err := Apply(ctx, d, resolve, ApplyOptions{Source: dir, Watch: true}); err != nil {
		t.Fatal(err)
	}
	write(path, "[mod]\nid='scoped'\ntargets=['one','two']")
	if _, err := Apply(ctx, d, resolve, ApplyOptions{Source: dir, Watch: true}); err == nil {
		t.Fatal("ambiguous watch")
	}
	write(path, "[mod]\nid='scoped'\ntargets=['absent']")
	if _, err := Apply(ctx, d, resolve, ApplyOptions{Source: dir}); err == nil {
		t.Fatal("missing app")
	}
}

func TestRemoteEntryContainment(t *testing.T) {
	base, err := url.Parse("https://example.test/pkg/mod.toml")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range []string{"//remote.test/mod.js", "https://example.test/escape.js", "%2e%2e/escape.js", "%zz"} {
		if _, err := resolveRemoteEntryURL(base, entry); err == nil {
			t.Error(entry)
		}
	}
	if _, err := resolveContainedFile(t.TempDir(), "../other.js"); err == nil {
		t.Fatal("escaped local root")
	}
	if _, err := Load(t.Context(), "https://", nil); err == nil {
		t.Fatal("missing origin")
	}
}
