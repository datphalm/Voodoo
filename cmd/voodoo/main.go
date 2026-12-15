package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/chromium"
	"voodoo/internal/clone"
	"voodoo/internal/electron"
	"voodoo/internal/mcp"
	"voodoo/internal/modpkg"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

func main() {
	os.Exit(runCLI(os.Args[1:]))
}

func runCLI(args []string) int {
	if len(args) == 0 {
		printUsage(os.Stderr)
		return 2
	}
	cmd, args := args[0], args[1:]
	if cmd == "help" && len(args) > 0 {
		if len(args) > 2 || args[0] == "_keep" || args[0] == "help" || len(args) == 2 && !validOperation(args[0], args[1]) {
			fmt.Fprintln(os.Stderr, "usage: voodoo help <command> [operation]")
			return 2
		}
		cmd, args = args[0], append(args[1:], "--help")
	}
	if cmd == "--version" {
		cmd = "version"
	}

	ctx := context.Background()
	drv := drivers{target.KindElectron: electron.New(), target.KindChromium: chromium.New()}

	var err error
	switch cmd {
	case "top", "init", "pack", "verify", "pull", "bench", "version":
		err = runTool(ctx, cmd, args)
	case "trace", "shader", "vdp", "graph", "diff", "branch", "replay", "expose", "wish", "layer", "graft", "ghost", "uia", "relay", "studio", "doctor", "wasm", "proto":
		err = runV3(ctx, cmd, args)
	case "scan":
		err = runScan(ctx, drv, args)
	case "attach":
		err = runAttach(ctx, drv, args)
	case "inject":
		err = runInject(ctx, drv, args)
	case "apply":
		err = runApply(ctx, drv, args)
	case "watch":
		if supervisorArgs(args) {
			err = runSupervisor(ctx, args)
		} else {
			err = runWatch(ctx, drv, args)
		}
	case "undo":
		err = runUndo(ctx, drv, args)
	case "inspect":
		err = runInspect(ctx, drv, args)
	case "heal":
		err = runHeal(ctx, drv, args)
	case "clone":
		err = runClone(ctx, drv, args)
	case "sidecar":
		err = runSidecar(ctx, args)
	case "mcp":
		if len(args) == 1 && (args[0] == "--help" || args[0] == "-h") {
			fmt.Println("Usage: voodoo mcp\nServe JSON-RPC over standard input and output. Diagnostics go to stderr.")
			return 0
		}
		if len(args) != 0 {
			fmt.Fprintln(os.Stderr, "usage: voodoo mcp")
			return 2
		}
		err = runMCP(ctx, drv)
	case "_keep":
		err = cdp.RunKeeper()
	case "-h", "--help", "help":
		printUsage(os.Stdout)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "voodoo: unknown command %q (see voodoo --help)\n", cmd)
		return 2
	}

	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintf(os.Stderr, "voodoo: %v\n", err)
		return 1
	}
	return 0
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `voodoo — The runtime is yours.

Usage:
  voodoo scan [--json]
  voodoo attach <app-or-path> [--port N] [--relaunch] [--isolated] [--timeout 15s] [--json] [-- args...]
  voodoo inject <app-or-path> <script.js> [--watch] [--sidecar] [--asar] [--dry-run] [--port N] [--relaunch] [--isolated] [--timeout 20s] [--json] [-- args...]
  voodoo apply <dir-or-toml-or-url> [app] [--lock] [--watch] [--sidecar] [--asar] [--dry-run] [--port N] [--relaunch] [--isolated] [--timeout 20s] [--json] [-- args...]
  voodoo watch <app-or-path> <script.js> [--sidecar] [--port N] [--relaunch] [--isolated] [--timeout 20s]
  voodoo watch start <app> <package>... [--tab SUBSTR] [--lock] [--isolated]
  voodoo watch status [app] | remove <app> <mod-id> | stop <app>
  voodoo undo [--recover] [app-or-path|mod-id] [--mod id] [--app app] [--isolated] [--relaunch] [--json]
  voodoo inspect <app-or-path> [--dom] [--selector CSS] [--depth N] [--globals] [--modules] [--net] [--console] [--duration 5s] [--target SUBSTR] [--port N] [--relaunch] [--isolated] [--timeout 15s] [--json]
  voodoo heal <mod-path-or-id> [app] [--deep] [--prompt] [--duration 500ms] [--target SUBSTR] [--port N] [--isolated] [--timeout 15s] [--json]
  voodoo clone <app-or-path> [--out dir] [--duration 5s] [--target SUBSTR] [--port N] [--relaunch] [--isolated] [--timeout 15s] [--json]
  voodoo sidecar [start|stop|status] [--port N] [--foreground] [--json]
  voodoo mcp

Runtime commands:
  voodoo vdp connect|list|disconnect        voodoo graph query|read|write|invoke|watch
  voodoo wasm inspect|export-memory|set-global|count|restore
  voodoo proto inspect|edit                 voodoo replay record|serve|stop
  voodoo diff capture|compare|drop               voodoo branch list|fork|checkout|rewind|diff|merge|checkpoint
  voodoo expose start|status|stop           voodoo wish compile|verify
  voodoo layer attach|list|detach           voodoo graft attach|list|detach
  voodoo ghost click|key|text               voodoo uia tree|query|invoke|set-value|toggle|select|remove-from-selection
  voodoo relay serve|join|leave|status             voodoo studio start|status|stop
  voodoo trace start|snapshot|stop [--app APP] [--out PATH] [--format json|mermaid]
  voodoo wish compile --from-trace FILE [--event N] --out DIR
  voodoo shader install|inspect|patch|undo --app APP [--config JSON] [--reload]
  voodoo init DIR [--id ID]               voodoo pack DIR [--out FILE] [--refresh-lock]
  voodoo verify SOURCE [--sha256 HASH]     voodoo pull SOURCE DEST [--sha256 HASH]
  voodoo top [--once]                     voodoo bench [--n N] [--runs N] [--out FILE]
  voodoo doctor [--json] [--out report.json]  voodoo version [--json]
  voodoo <command> --help                  voodoo help <command> [operation]

Chrome, Edge, Brave, Discord and Obsidian use dedicated profiles for live sessions.
Select one page with --tab ID-or-substring. In Chromium, --url http(s)://... opens
a page after apply hooks are ready. CEF and WebView2 endpoints require --port.`)
}

func runScan(ctx context.Context, drv target.Driver, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := parseFlags(fs, args); err != nil {
		return err
	}

	if fs.NArg() != 0 {
		return errors.New("usage: voodoo scan [--json]")
	}
	apps, err := drv.Scan(ctx)
	if err != nil {
		return err
	}
	if *jsonOut {
		if apps == nil {
			apps = []target.App{}
		}
		return writeJSON(apps)
	}
	if len(apps) == 0 {
		fmt.Println("No compatible apps discovered.")
		return nil
	}

	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "ID\tVERSION\tFUSES\tVECTORS\tSTATUS\tBINARY")
	for _, a := range apps {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\t%s\n",
			a.ID,
			dashIfEmpty(a.Version),
			formatFusesSummary(a.Fuses),
			strings.Join(a.Vectors, ","),
			formatStatus(a),
			a.ExePath,
		)
	}
	return w.Flush()
}

type attachFlagValues struct {
	tab, url *string
	port     *int
	relaunch *bool
	isolated *bool
	timeout  *time.Duration
}

func bindAttachFlags(fs *flag.FlagSet, defaultTimeout time.Duration) attachFlagValues {
	return attachFlagValues{
		tab:      fs.String("tab", "", "target tab ID or unique title/URL substring"),
		url:      fs.String("url", "", "open HTTP(S) URL in an isolated browser tab"),
		port:     fs.Int("port", 0, "CDP port (default auto 9222-9299)"),
		relaunch: fs.Bool("relaunch", false, "gracefully close running instance and relaunch with CDP"),
		isolated: fs.Bool("isolated", false, "launch side-by-side with isolated user data dir"),
		timeout:  fs.Duration("timeout", defaultTimeout, "CDP attach timeout"),
	}
}

func (a attachFlagValues) options(extra []string) target.AttachOptions {
	return target.AttachOptions{
		Tab: *a.tab, URL: *a.url,
		Port:      *a.port,
		Relaunch:  *a.relaunch,
		Isolated:  *a.isolated,
		Timeout:   *a.timeout,
		ExtraArgs: extra,
	}
}

func runAttach(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	af := bindAttachFlags(fs, 15*time.Second)
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, reordered); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: voodoo attach <app-or-path> [--port N] [--relaunch] [--isolated]")
	}

	app, err := resolveApp(ctx, drv, fs.Arg(0))
	if err != nil {
		return err
	}

	res, err := drv.Attach(ctx, app, af.options(passthrough))
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(res)
	}

	state := "spawned"
	if res.Reused {
		state = "reused"
	}
	if res.Isolated {
		state += " (isolated)"
	}
	fmt.Printf("target:   %s (%s)\n", res.AppID, state)
	fmt.Printf("pid:      %d\n", res.PID)
	fmt.Printf("endpoint: http://127.0.0.1:%d\n", res.Port)
	if res.Browser != "" {
		fmt.Printf("browser:  %s (CDP %s)\n", res.Browser, res.ProtocolVersion)
	}
	if res.BrowserWSURL != "" {
		fmt.Printf("ws:       %s\n", res.BrowserWSURL)
	}
	if res.UserDataDir != "" {
		fmt.Printf("profile:  %s\n", res.UserDataDir)
	}
	if len(res.Targets) == 0 {
		fmt.Println("\nNo live inspectable targets reported yet.")
		return nil
	}

	fmt.Println()
	w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
	fmt.Fprintln(w, "TYPE\tTITLE\tURL\tWS")
	for _, t := range res.Targets {
		fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", t.Type, truncate(t.Title, 32), truncate(t.URL, 48), t.WebSocketDebuggerURL)
	}
	return w.Flush()
}

func runInject(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("inject", flag.ContinueOnError)
	af := bindAttachFlags(fs, 20*time.Second)
	watch := fs.Bool("watch", false, "watch script and hot-reload on save")
	useSidecar := fs.Bool("sidecar", false, "auto-start and attach local sidecar superpower server")
	asar := fs.Bool("asar", false, "offline reversible ASAR/unpacked patch fallback")
	dryRun := fs.Bool("dry-run", false, "validate target and print plan without modifying")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, reordered); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: voodoo inject <app-or-path> <script.js> [--watch] [--sidecar] [--asar] [--dry-run] [--port N] [--relaunch] [--isolated]")
	}

	app, err := resolveApp(ctx, drv, fs.Arg(0))
	if err != nil {
		return err
	}

	mode := target.ModeCDP
	if *asar {
		mode = target.ModeAsar
	}
	res, err := drv.Inject(ctx, app, target.InjectOptions{
		ScriptPath: fs.Arg(1),
		Mode:       mode,
		Watch:      *watch,
		DryRun:     *dryRun,
		Sidecar:    *useSidecar,
		Attach:     af.options(passthrough),
	})
	if err != nil {
		return err
	}
	if res == nil {
		return nil
	}
	if *jsonOut {
		return writeJSON(res)
	}
	return printInjectResult(res)
}

func printInjectResult(res *target.InjectResult) error {
	suffix := ""
	if res.Isolated {
		suffix = " (isolated)"
	}
	if res.DryRun {
		suffix += " [dry-run]"
	}
	fmt.Printf("target:   %s%s\n", res.AppID, suffix)
	fmt.Printf("mode:     %s\n", res.Mode)
	fmt.Printf("script:   %s\n", res.ScriptPath)
	fmt.Printf("elapsed:  %.1fms\n", res.ElapsedMs)
	if res.Port > 0 {
		fmt.Printf("endpoint: http://127.0.0.1:%d (pid %d)\n", res.Port, res.PID)
	} else if res.PID > 0 {
		fmt.Printf("pid:      %d\n", res.PID)
	}
	if res.SidecarURL != "" {
		fmt.Printf("sidecar:  %s\n", res.SidecarURL)
	}
	if res.Patch != nil {
		fmt.Printf("target:   %s\n", res.Patch.TargetPath)
		fmt.Printf("backup:   %s\n", res.Patch.BackupPath)
		fmt.Printf("orig-sha: %s\n", res.Patch.OrigSHA256)
		if res.Patch.PatchedSHA256 != "" {
			fmt.Printf("new-sha:  %s\n", res.Patch.PatchedSHA256)
		}
	}
	if len(res.Pages) > 0 {
		fmt.Println()
		w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(w, "TARGET\tTITLE\tURL")
		for _, p := range res.Pages {
			fmt.Fprintf(w, "%s\t%s\t%s\n", truncate(p.TargetID, 12), truncate(p.Title, 28), truncate(p.URL, 64))
		}
		return w.Flush()
	}
	return nil
}

func runApply(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	af := bindAttachFlags(fs, 20*time.Second)
	source := fs.Uint64("source", 0, "explicit graft source HWND, decimal or 0x...")
	pid := fs.Uint64("pid", 0, "authorized local target process")
	hwnd := fs.Uint64("hwnd", 0, "authorized local target window")
	room := fs.String("room", "", "path to explicitly trusted room credentials for room.sync")
	lock := fs.Bool("lock", false, "verify voodoo.lock before any target mutation")
	watch := fs.Bool("watch", false, "watch mod entry and hot-reload on save")
	useSidecar := fs.Bool("sidecar", false, "force local sidecar superpower server")
	asar := fs.Bool("asar", false, "offline reversible ASAR/unpacked patch fallback")
	dryRun := fs.Bool("dry-run", false, "validate target and mod without modifying")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, reordered); err != nil {
		return err
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return errors.New("usage: voodoo apply <dir-or-toml-or-url> [app] [--watch] [--isolated] [--relaunch] [--asar] [--sidecar] [--dry-run] [--json]")
	}

	mode := target.ModeCDP
	if *asar {
		mode = target.ModeAsar
	}
	if *source > 1<<32-1 {
		return errors.New("invalid source HWND")
	}
	if fs.Arg(1) == "local" {
		// Driver recipes have no window identity. Reject explicitly supplied
		// window flags, even zero-valued ones, before reading any room file.
		if *pid == 0 {
			var invalid string
			fs.Visit(func(f *flag.Flag) {
				switch f.Name {
				case "json", "dry-run", "lock", "sidecar":
				default:
					invalid = f.Name
				}
			})
			if invalid != "" {
				return fmt.Errorf("--%s is unavailable for driver recipes (window packages require --pid N)", invalid)
			}
			if len(passthrough) != 0 {
				return errors.New("driver recipes do not accept program arguments")
			}
			r, err := session.LocalDriverRequest(ctx, fs.Arg(0), *lock)
			if err != nil {
				return err
			}
			if *dryRun {
				return writeJSON(map[string]any{"mod": r.Name, "target": "local", "dryRun": true})
			}
			result, err := session.Do(ctx, "driver.apply", r)
			if err != nil {
				return err
			}
			return writeJSON(result)
		}
		if *watch || *asar || *af.isolated || *af.relaunch || *af.url != "" || *af.tab != "" || *af.port != 0 || len(passthrough) != 0 || *pid < 2 || *pid > 1<<32-1 || *hwnd > 1<<32-1 {
			return errors.New("native apply needs --pid N and optional --hwnd and --source, without browser flags")
		}
		pkg, err := modpkg.Load(ctx, fs.Arg(0), nil)
		if err != nil {
			return err
		}
		if err := pkg.Validate(*lock); err != nil {
			return err
		}
		if len(pkg.Manifest.Drivers) != 0 {
			return errors.New("driver recipes must be applied without a window or PID")
		}
		r := session.Request{Target: "local", From: pkg.ManifestPath, Name: pkg.Manifest.Mod.ID, PID: uint32(*pid), HWND: uintptr(*hwnd), Source: uintptr(*source)}
		if *room != "" {
			if r.Config, err = inputJSON("@" + *room); err != nil {
				return err
			}
			if len(r.Config) > 8192 {
				return errors.New("oversize room credentials")
			}
		}
		if *lock {
			r.Action = "locked"
		}
		if *dryRun {
			return writeJSON(pkg.Manifest.Mod)
		}
		result, err := session.Do(ctx, "native.apply", r)
		if err != nil {
			return err
		}
		return writeJSON(result)
	}
	if *pid != 0 || *hwnd != 0 || *room != "" {
		return errors.New("--pid, --hwnd and --room require a local target")
	}
	res, err := modpkg.Apply(ctx, drv, appResolver(drv), modpkg.ApplyOptions{
		SourceHWND:   uintptr(*source),
		Source:       fs.Arg(0),
		Lock:         *lock,
		AppQuery:     fs.Arg(1),
		Mode:         mode,
		Watch:        *watch,
		DryRun:       *dryRun,
		ForceSidecar: *useSidecar,
		Attach:       af.options(passthrough),
	})
	if err != nil {
		return err
	}
	if res == nil {
		return nil
	}
	if *jsonOut {
		return writeJSON(res)
	}

	fmt.Printf("mod:      %s v%s (%s)\n", res.Mod.ID, res.Mod.Version, res.Mod.Name)
	fmt.Printf("manifest: %s\n", res.ManifestPath)
	if len(res.Mod.Capabilities) > 0 {
		fmt.Printf("caps:     %s", strings.Join(res.Mod.Capabilities, ", "))
		if res.AutoSidecar {
			fmt.Print(" (sidecar auto-enabled)")
		}
		fmt.Println()
	}
	for i, t := range res.Targets {
		if i > 0 || len(res.Targets) == 1 {
			fmt.Println()
		}
		if err := printInjectResult(t); err != nil {
			return err
		}
	}
	return nil
}

func runHeal(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("heal", flag.ContinueOnError)
	af := bindAttachFlags(fs, 15*time.Second)
	deep := fs.Bool("deep", false, "recover selectors and JS anchors from a live baseline")
	promptOnly := fs.Bool("prompt", false, "emit agent-ready repair prompt")
	duration := fs.Duration("duration", 500*time.Millisecond, "console/exception capture window")
	targetSub := fs.String("target", "", "substring filter matching target ID, title, or URL")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, reordered); err != nil {
		return err
	}
	if fs.NArg() < 1 || fs.NArg() > 2 {
		return errors.New("usage: voodoo heal <mod-path-or-id> [app] [--prompt] [--duration 500ms] [--isolated] [--json]")
	}

	rep, err := modpkg.Heal(ctx, drv, appResolver(drv), modpkg.HealOptions{
		Source:        fs.Arg(0),
		AppQuery:      fs.Arg(1),
		Target:        *targetSub,
		Duration:      *duration,
		IncludePrompt: *promptOnly,
		Deep:          *deep,
		Attach:        af.options(passthrough),
	})
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(rep)
	}
	if *promptOnly {
		fmt.Print(rep.RepairPrompt)
		return nil
	}

	iso := ""
	if rep.Isolated {
		iso = " (isolated)"
	}
	fmt.Printf("mod:      %s v%s\n", rep.Mod.ID, rep.Mod.Version)
	fmt.Printf("target:   %s%s | http://127.0.0.1:%d (pid %d)\n", rep.AppID, iso, rep.Port, rep.PID)
	fmt.Printf("page:     %s (%s)\n", dashIfEmpty(rep.Page.Title), rep.Page.URL)
	fmt.Printf("status:   %s (missing=%d exceptions=%d modActive=%v %.1fms)\n",
		rep.Status, rep.MissingCount, len(rep.Exceptions), rep.ModActive, rep.ElapsedMs)

	if len(rep.Checks) > 0 {
		fmt.Println()
		w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(w, "KIND\tANCHOR\tSTATE\tDETAIL")
		for _, c := range rep.Checks {
			state := "ok"
			detail := c.Detail
			if !c.OK {
				state = "BROKEN"
				if len(c.Candidates) > 0 {
					detail += " -> candidates: " + strings.Join(c.Candidates, ", ")
				}
			}
			fmt.Fprintf(w, "%s\t%s\t%s\t%s\n", c.Kind, c.Target, state, detail)
		}
		_ = w.Flush()
	}
	if rep.RepairPrompt != "" {
		fmt.Printf("\n%s", rep.RepairPrompt)
	}
	return nil
}

func runClone(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("clone", flag.ContinueOnError)
	af := bindAttachFlags(fs, 15*time.Second)
	outDir := fs.String("out", "", "output directory (default ./clone-<app>)")
	duration := fs.Duration("duration", 5*time.Second, "network capture window")
	targetSub := fs.String("target", "", "substring filter matching target ID, title, or URL")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, reordered); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: voodoo clone <app-or-path> [--out dir] [--duration 5s] [--isolated] [--json]")
	}

	app, err := resolveApp(ctx, drv, fs.Arg(0))
	if err != nil {
		return err
	}
	res, err := clone.Run(ctx, drv, app, clone.Options{
		OutDir:   *outDir,
		Duration: *duration,
		Target:   *targetSub,
		Attach:   af.options(passthrough),
	})
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(res)
	}
	iso := ""
	if res.Isolated {
		iso = " (isolated)"
	}
	fmt.Printf("target:    %s%s\n", res.AppID, iso)
	fmt.Printf("out:       %s\n", res.OutDir)
	fmt.Printf("blueprint: %s\n", res.BlueprintPath)
	fmt.Printf("shell:     %s + %s\n", res.HTMLPath, res.JSPath)
	fmt.Printf("captured:  %d region(s), %d endpoint(s), %d websocket(s) (%.1fms)\n",
		res.Regions, res.Endpoints, res.WebSockets, res.ElapsedMs)
	return nil
}

func runWatch(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	af := bindAttachFlags(fs, 20*time.Second)
	useSidecar := fs.Bool("sidecar", false, "auto-start and attach local sidecar superpower server")

	if err := parseFlags(fs, reordered); err != nil {
		return err
	}
	if fs.NArg() != 2 {
		return errors.New("usage: voodoo watch <app-or-path> <script.js> [--sidecar] [--port N] [--relaunch] [--isolated]")
	}

	app, err := resolveApp(ctx, drv, fs.Arg(0))
	if err != nil {
		return err
	}
	return drv.Watch(ctx, app, target.InjectOptions{
		ScriptPath: fs.Arg(1),
		Mode:       target.ModeCDP,
		Watch:      true,
		Sidecar:    *useSidecar,
		Attach:     af.options(passthrough),
	})
}

func runUndo(ctx context.Context, drv target.Driver, args []string) error {
	fs := flag.NewFlagSet("undo", flag.ContinueOnError)
	recoverWAL := fs.Bool("recover", false, "recover orphaned resources after normal shutdown")
	mod := fs.String("mod", "", "specific package ID")
	appName := fs.String("app", "", "limit mod undo to this target")
	isolated := fs.Bool("isolated", false, "target isolated session")
	relaunch := fs.Bool("relaunch", false, "close running instance if needed to restore ASAR")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if fs.NArg() == 1 && strings.TrimSpace(fs.Arg(0)) == "" {
		return errors.New("empty undo target")
	}
	if *recoverWAL && (fs.NArg() != 0 || *mod != "") {
		return errors.New("--recover operates on all journaled resources")
	}
	if fs.NArg() > 1 || *mod != "" && fs.NArg() != 0 {
		return errors.New("usage: voodoo undo [app-or-mod-id] or --mod id [--app app]")
	}
	if fs.NArg() == 0 && *mod == "" {
		if *appName != "" || *isolated {
			return errors.New("specify an app or mod")
		}
		result, err := session.UndoAll(ctx, drv, appResolver(drv), *relaunch)
		if *recoverWAL {
			report, recoveryErr := session.Recover(ctx)
			if e := writeJSON(map[string]any{"undo": result, "recovery": report}); e != nil {
				return e
			}
			return errors.Join(err, recoveryErr)
		}
		if err != nil {
			return err
		}
		return writeJSON(result)
	}
	// A handle only addresses the active local workspace. Never fall back
	// to desktop discovery or a potentially unrelated package on failure.
	if *mod == "" && session.IsUndoHandle(fs.Arg(0)) {
		if *isolated || *relaunch || (*appName != "" && *appName != "local") {
			return errors.New("expected a local undo handle without desktop flags")
		}
		result, err := session.Do(ctx, "undo.handle", session.Request{Target: "local", Name: fs.Arg(0)})
		if err != nil {
			return err
		}
		return writeJSON(result)
	}
	if *mod == "" && !*isolated && (*appName == "" || *appName == "local") && fs.Arg(0) == "local" {
		result, e := session.Do(ctx, "undo.target", session.Request{Target: "local"})
		if e != nil {
			return e
		}
		return writeJSON(result)
	}
	var app target.App
	var err error
	if *mod == "" {
		app, err = resolveApp(ctx, drv, fs.Arg(0))
		if err != nil {
			*mod = fs.Arg(0)
		}
	}
	if *mod != "" {
		for _, rec := range target.LoadAppliedMods() {
			if rec.ModID != *mod || (*appName != "" && rec.AppID != *appName) || (*isolated && !rec.Isolated) {
				continue
			}
			if rec.Mode == target.ModeAsar {
				a, e := resolveApp(ctx, drv, rec.AppID)
				if e != nil {
					return e
				}
				result, e := drv.Undo(ctx, a, target.UndoOptions{Relaunch: *relaunch})
				if e != nil {
					return e
				}
				return writeJSON(result)
			}
		}
		result, e := session.Do(ctx, "undo.mod", session.Request{Target: session.TargetKey(*appName, *isolated), Name: *mod})
		if e != nil {
			return e
		}
		return writeJSON(result)
	}
	res, err := drv.Undo(ctx, app, target.UndoOptions{
		Isolated: *isolated,
		Relaunch: *relaunch,
	})
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(res)
	}
	fmt.Printf("target: %s", res.AppID)
	if res.Isolated {
		fmt.Print(" (isolated)")
	}
	fmt.Println()
	if res.CDPRestoredPages > 0 {
		fmt.Printf("cdp:    torn down on %d live page(s)\n", res.CDPRestoredPages)
	}
	if res.PatchRestored != "" {
		fmt.Printf("patch:  restored %s (sha256 %s)\n", res.PatchRestored, res.OrigSHA256)
	}
	return nil
}

func runInspect(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	af := bindAttachFlags(fs, 15*time.Second)
	dom := fs.Bool("dom", false, "inspect bounded semantic DOM tree")
	selector := fs.String("selector", "", "CSS selector root for DOM inspection")
	depth := fs.Int("depth", 4, "max DOM depth (1-10)")
	globals := fs.Bool("globals", false, "inspect non-native window globals and preload bridges")
	modules := fs.Bool("modules", false, "detect active bundler/framework/store internals")
	netFlag := fs.Bool("net", false, "capture live HTTP requests and WebSocket frames")
	conFlag := fs.Bool("console", false, "capture live console messages and exceptions")
	duration := fs.Duration("duration", 0, "capture duration for --net / --console")
	targetSub := fs.String("target", "", "substring filter matching target ID, title, or URL")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, reordered); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New("usage: voodoo inspect <app-or-path> [--dom] [--selector CSS] [--depth N] [--globals] [--modules] [--net] [--console] [--duration 5s] [--json]")
	}

	app, err := resolveApp(ctx, drv, fs.Arg(0))
	if err != nil {
		return err
	}
	res, err := drv.Inspect(ctx, app, target.InspectOptions{
		DOM:      *dom,
		Globals:  *globals,
		Modules:  *modules,
		Net:      *netFlag,
		Console:  *conFlag,
		Selector: *selector,
		Depth:    *depth,
		Duration: *duration,
		Target:   *targetSub,
		Attach:   af.options(passthrough),
	})
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(res)
	}
	printInspectSummary(res)
	return nil
}

func runSidecar(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("sidecar", flag.ContinueOnError)
	port := fs.Int("port", 0, "loopback listen port (default 17890)")
	foreground := fs.Bool("foreground", false, "run sidecar in foreground instead of detaching")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := parseFlags(fs, args); err != nil {
		return err
	}

	if fs.NArg() > 1 {
		return errors.New("expected one sidecar operation")
	}
	sub := "status"
	if *foreground {
		sub = "start"
	}
	if fs.NArg() > 0 {
		sub = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}

	if sub != "start" && (*foreground || *port != 0) {
		return errors.New("--port and --foreground require sidecar start")
	}
	switch sub {
	case "start":
		if *foreground {
			sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
			defer stop()
			return sidecar.ServeForeground(sigCtx, *port, session.New)
		}
		_, st, err := sidecar.Ensure(ctx, *port)
		if err != nil {
			return err
		}
		if *jsonOut {
			return writeJSON(st)
		}
		mode := "spawned"
		if st.Reused {
			mode = "reused"
		}
		fmt.Printf("sidecar:  running (%s)\n", mode)
		fmt.Printf("pid:      %d\n", st.PID)
		fmt.Printf("endpoint: %s\n", st.URL)
		fmt.Printf("ws:       %s\n", st.WSURL)
		return nil

	case "stop":
		st, err := sidecar.Stop(ctx)
		if err != nil {
			return err
		}
		if *jsonOut {
			return writeJSON(st)
		}
		if st.Addr != "" {
			fmt.Printf("sidecar: stopped (%s pid %d)\n", st.Addr, st.PID)
		} else {
			fmt.Println("sidecar: not running")
		}
		return nil

	case "status":
		_, st := sidecar.Active(ctx)
		if st == nil {
			st = &sidecar.Status{Running: false}
		}
		if *jsonOut {
			return writeJSON(st)
		}
		if !st.Running {
			fmt.Println("sidecar: stopped")
			return nil
		}
		fmt.Println("sidecar:  running")
		fmt.Printf("pid:      %d\n", st.PID)
		fmt.Printf("endpoint: %s\n", st.URL)
		fmt.Printf("ws:       %s\n", st.WSURL)
		fmt.Printf("uptime:   %dms\n", st.UptimeMs)
		fmt.Printf("rooms:    %d (%d peer(s))\n", st.Rooms, st.RoomPeers)
		fmt.Printf("bus:      %d peer(s), %d topic(s)\n", st.BusPeers, st.BusTopics)
		return nil

	default:
		return errors.New("usage: voodoo sidecar [start|stop|status] [--port N] [--foreground] [--json]")
	}
}

func runMCP(ctx context.Context, drv target.Driver) error {
	// Lock the real stdout pipe for JSON-RPC framing so stray prints go to stderr.
	rpcOut := os.Stdout
	os.Stdout = os.Stderr

	sigCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return mcp.Serve(sigCtx, os.Stdin, rpcOut, drv, appResolver(drv))
}

func resolveApp(ctx context.Context, drv target.Driver, query string) (target.App, error) {
	if app, ok, err := chromium.Resolve(ctx, query); ok || err != nil {
		return app, err
	}
	return electron.ResolveApp(ctx, drv, query)
}

func appResolver(drv target.Driver) func(context.Context, string) (target.App, error) {
	return func(c context.Context, q string) (target.App, error) {
		return resolveApp(c, drv, q)
	}
}

func printInspectSummary(res *target.InspectResult) {
	mode := ""
	if res.Isolated {
		mode = " (isolated)"
	}
	fmt.Printf("target:   %s%s\n", res.AppID, mode)
	fmt.Printf("endpoint: http://127.0.0.1:%d (pid %d)\n", res.Port, res.PID)
	fmt.Printf("page:     %s (%s)\n", dashIfEmpty(res.Page.Title), res.Page.URL)
	if len(res.OtherPages) > 0 {
		fmt.Printf("other:    %d more eligible page target(s)\n", len(res.OtherPages))
	}
	fmt.Printf("elapsed:  %.1fms\n", res.ElapsedMs)

	if rt := res.Runtime; rt != nil {
		fmt.Printf("\n== Runtime ==\n")
		fmt.Printf("nodeIntegration: %v", rt.NodeIntegration)
		if rt.Voodoo != nil && rt.Voodoo.Active {
			fmt.Printf(" | voodoo mod: %s (%s)", rt.Voodoo.Script, truncate(rt.Voodoo.Rev, 12))
			if rt.Voodoo.SidecarURL != "" {
				fmt.Printf(" [sidecar %s]", rt.Voodoo.SidecarURL)
			}
		}
		fmt.Println()
		for _, b := range rt.Bridges {
			tag := ""
			if b.Frozen {
				tag = " [frozen]"
			}
			fmt.Printf("bridge:  %s%s -> %s\n", b.Name, tag, strings.Join(b.Keys, ", "))
		}
		for _, m := range rt.Bundlers {
			fmt.Printf("module:  %s", m.Kind)
			if m.Global != "" {
				fmt.Printf(" (%s)", m.Global)
			}
			if m.Chunks > 0 || m.Modules > 0 {
				fmt.Printf(" chunks=%d modules=%d", m.Chunks, m.Modules)
			}
			if m.Root != "" {
				fmt.Printf(" root=%s", m.Root)
			}
			if len(m.Components) > 0 {
				fmt.Printf(" [%s]", strings.Join(m.Components, ", "))
			}
			if m.Detail != "" {
				fmt.Printf(" — %s", m.Detail)
			}
			fmt.Println()
		}
		if len(rt.Globals) > 0 {
			fmt.Printf("globals: showing %d of %d custom window keys\n", len(rt.Globals), rt.TotalCustomGlobals)
			w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			for _, g := range rt.Globals {
				fmt.Fprintf(w, "  %s\t%s\t%s\n", g.Name, g.Type, truncate(g.Preview, 68))
			}
			_ = w.Flush()
		}
	}

	if d := res.DOM; d != nil {
		fmt.Printf("\n== DOM (%s) ==\n", d.Selector)
		fmt.Printf("elements: %d | viewport: %s | ready: %s | emitted: %d", d.TotalElements, d.Viewport, d.ReadyState, d.EmittedNodes)
		if d.TruncatedNodes > 0 {
			fmt.Printf(" (+%d truncated)", d.TruncatedNodes)
		}
		fmt.Println()
		if !d.Matched {
			fmt.Printf("no element matched selector %q\n", d.Selector)
		} else if d.Root != nil {
			printDOMNode(d.Root, 0)
		}
	}

	if n := res.Network; n != nil {
		fmt.Printf("\n== Network (%dms) ==\n", n.DurationMs)
		fmt.Printf("http: %d (%d static ignored) | ws frames: %d (%d socket(s))\n", n.TotalRequests, n.IgnoredStatic, n.TotalWSFrames, len(n.WebSockets))
		if len(n.Requests) > 0 {
			w := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
			fmt.Fprintln(w, "  METHOD\tSTATUS\tTYPE\tURL\tDETAIL")
			for _, r := range n.Requests {
				detail := r.Error
				if detail == "" && r.BodyPreview != "" {
					detail = truncate(r.BodyPreview, 56)
				} else if detail == "" && r.PostDataPreview != "" {
					detail = "req:" + truncate(r.PostDataPreview, 52)
				}
				fmt.Fprintf(w, "  %s\t%d\t%s\t%s\t%s\n", r.Method, r.Status, dashIfEmpty(r.Type), truncate(r.URL, 72), detail)
			}
			_ = w.Flush()
		}
		for _, u := range n.WebSockets {
			fmt.Printf("  ws: %s\n", u)
		}
		for _, f := range n.WSFrames {
			fmt.Printf("  ws[%s] %s %dB op=%d %s\n", f.Direction, truncate(f.URL, 40), f.PayloadBytes, f.Opcode, truncate(f.Preview, 80))
		}
	}

	if c := res.Console; c != nil {
		fmt.Printf("\n== Console (%dms, %d entries) ==\n", c.DurationMs, c.TotalEntries)
		for _, e := range c.Entries {
			src := ""
			if e.Source != "" {
				src = " (" + truncate(e.Source, 48) + ")"
			}
			fmt.Printf("  [%s] %s%s\n", e.Level, truncate(e.Text, 120), src)
		}
	}
}

func printDOMNode(n *target.DOMNode, indent int) {
	if n == nil {
		return
	}
	pad := strings.Repeat("  ", indent)
	var head strings.Builder
	head.WriteString("<")
	head.WriteString(n.Tag)
	if n.ID != "" {
		head.WriteString("#")
		head.WriteString(n.ID)
	}
	for _, cls := range n.Classes {
		head.WriteString(".")
		head.WriteString(cls)
	}
	for k, v := range n.Attrs {
		head.WriteString(" ")
		head.WriteString(k)
		head.WriteString("=")
		head.WriteString(fmt.Sprintf("%q", v))
	}
	head.WriteString(">")
	if n.Rect != "" {
		head.WriteString(" [")
		head.WriteString(n.Rect)
		head.WriteString("]")
	}
	if n.Text != "" {
		head.WriteString(" ")
		head.WriteString(fmt.Sprintf("%q", n.Text))
	}
	fmt.Println(pad + head.String())
	for _, ch := range n.Children {
		printDOMNode(ch, indent+1)
	}
	if n.MoreChildren > 0 {
		fmt.Printf("%s  ... (+%d children)\n", pad, n.MoreChildren)
	}
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func splitPassthrough(args []string) ([]string, []string) {
	for i, a := range args {
		if a == "--" {
			return args[:i], args[i+1:]
		}
	}
	return args, nil
}

func formatFusesSummary(f target.FuseProfile) string {
	if !f.Present {
		return "-"
	}
	return fmt.Sprintf("v%d:%s", f.Version, f.Raw)
}

func formatStatus(a target.App) string {
	if len(a.Running) == 0 {
		return "stopped"
	}
	mainPID, isoPID, isoPort := 0, 0, 0
	for _, p := range a.Running {
		if !p.Isolated {
			if p.CDPPort > 0 && p.CDPPort == a.ActivePort {
				mainPID = p.PID
			} else if p.IsMain && mainPID == 0 {
				mainPID = p.PID
			}
			continue
		}
		if p.IsMain && p.CDPPort > 0 && isoPort == 0 {
			isoPort = p.CDPPort
			isoPID = p.PID
		}
	}
	if a.ActivePort > 0 {
		return fmt.Sprintf("attached (:%d pid %d)", a.ActivePort, mainPID)
	}
	if mainPID == 0 && isoPort > 0 {
		return fmt.Sprintf("attached:isolated (:%d pid %d)", isoPort, isoPID)
	}
	if mainPID == 0 {
		mainPID = a.Running[0].PID
	}
	return fmt.Sprintf("running (pid %d)", mainPID)
}

func dashIfEmpty(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-3]) + "..."
}
