package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"voodoo/internal/electron"
	"voodoo/internal/target"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}

	ctx := context.Background()
	drv := electron.New()

	var err error
	switch os.Args[1] {
	case "scan":
		err = runScan(ctx, drv, os.Args[2:])
	case "attach":
		err = runAttach(ctx, drv, os.Args[2:])
	case "inject":
		err = runInject(ctx, drv, os.Args[2:])
	case "watch":
		err = runWatch(ctx, drv, os.Args[2:])
	case "undo":
		err = runUndo(ctx, drv, os.Args[2:])
	case "_keep":
		err = runKeep(os.Args[2:])
	case "-h", "--help", "help":
		printUsage()
		return
	default:
		printUsage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "voodoo: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `voodoo — universal live software-modding engine

Usage:
  voodoo scan [--json]
  voodoo attach <app-or-path> [--port N] [--relaunch] [--isolated] [--timeout 15s] [--json] [-- args...]
  voodoo inject <app-or-path> <script.js> [--watch] [--asar] [--dry-run] [--port N] [--relaunch] [--isolated] [--timeout 20s] [--json] [-- args...]
  voodoo watch <app-or-path> <script.js> [--port N] [--relaunch] [--isolated] [--timeout 20s]
  voodoo undo <app-or-path> [--isolated] [--relaunch] [--json]`)
}

func runScan(ctx context.Context, drv target.Driver, args []string) error {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "output JSON")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"json": true})); err != nil {
		return err
	}

	apps, err := drv.Scan(ctx)
	if err != nil {
		return err
	}
	if *jsonOut {
		return writeJSON(apps)
	}
	if len(apps) == 0 {
		fmt.Println("No Electron apps discovered.")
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
	port     *int
	relaunch *bool
	isolated *bool
	timeout  *time.Duration
}

func bindAttachFlags(fs *flag.FlagSet, defaultTimeout time.Duration) attachFlagValues {
	return attachFlagValues{
		port:     fs.Int("port", 0, "CDP port (default auto 9222-9299)"),
		relaunch: fs.Bool("relaunch", false, "gracefully close running instance and relaunch with CDP"),
		isolated: fs.Bool("isolated", false, "launch side-by-side with isolated user data dir"),
		timeout:  fs.Duration("timeout", defaultTimeout, "CDP attach timeout"),
	}
}

func (a attachFlagValues) options(extra []string) target.AttachOptions {
	return target.AttachOptions{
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

	if err := fs.Parse(reorderFlags(reordered, map[string]bool{"relaunch": true, "isolated": true, "json": true})); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: voodoo attach <app-or-path> [--port N] [--relaunch] [--isolated]")
	}

	app, err := resolveTargetApp(ctx, drv, fs.Arg(0))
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
	asar := fs.Bool("asar", false, "offline reversible ASAR/unpacked patch fallback")
	dryRun := fs.Bool("dry-run", false, "validate target and print plan without modifying")
	jsonOut := fs.Bool("json", false, "output JSON")

	bools := map[string]bool{
		"watch": true, "asar": true, "dry-run": true,
		"relaunch": true, "isolated": true, "json": true,
	}
	if err := fs.Parse(reorderFlags(reordered, bools)); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: voodoo inject <app-or-path> <script.js> [--watch] [--asar] [--dry-run] [--port N] [--relaunch] [--isolated]")
	}

	app, err := resolveTargetApp(ctx, drv, fs.Arg(0))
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

func runWatch(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	af := bindAttachFlags(fs, 20*time.Second)

	if err := fs.Parse(reorderFlags(reordered, map[string]bool{"relaunch": true, "isolated": true})); err != nil {
		return err
	}
	if fs.NArg() < 2 {
		return errors.New("usage: voodoo watch <app-or-path> <script.js> [--port N] [--relaunch] [--isolated]")
	}

	app, err := resolveTargetApp(ctx, drv, fs.Arg(0))
	if err != nil {
		return err
	}
	return drv.Watch(ctx, app, target.InjectOptions{
		ScriptPath: fs.Arg(1),
		Mode:       target.ModeCDP,
		Watch:      true,
		Attach:     af.options(passthrough),
	})
}

func runUndo(ctx context.Context, drv target.Driver, args []string) error {
	fs := flag.NewFlagSet("undo", flag.ContinueOnError)
	isolated := fs.Bool("isolated", false, "target isolated session")
	relaunch := fs.Bool("relaunch", false, "close running instance if needed to restore ASAR")
	jsonOut := fs.Bool("json", false, "output JSON")

	if err := fs.Parse(reorderFlags(args, map[string]bool{"isolated": true, "relaunch": true, "json": true})); err != nil {
		return err
	}
	if fs.NArg() < 1 {
		return errors.New("usage: voodoo undo <app-or-path> [--isolated] [--relaunch]")
	}

	app, err := resolveTargetApp(ctx, drv, fs.Arg(0))
	if err != nil {
		return err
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

func runKeep(args []string) error {
	fs := flag.NewFlagSet("_keep", flag.ContinueOnError)
	appID := fs.String("app", "", "")
	wsURL := fs.String("ws", "", "")
	scriptPath := fs.String("script", "", "")
	isolated := fs.Bool("isolated", false, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *appID == "" || *wsURL == "" || *scriptPath == "" {
		return errors.New("_keep requires --app, --ws, and --script")
	}
	return electron.RunKeeper(*appID, *wsURL, *scriptPath, *isolated)
}

func resolveTargetApp(ctx context.Context, drv target.Driver, query string) (target.App, error) {
	if st, err := os.Stat(query); err == nil && !st.IsDir() {
		return electron.AppFromExe(query)
	}
	apps, err := drv.Scan(ctx)
	if err != nil {
		return target.App{}, err
	}

	q := strings.ToLower(strings.TrimSpace(query))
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

// reorderFlags hoists flags before positional args because flag.FlagSet stops at the first non-flag token.
func reorderFlags(args []string, boolFlags map[string]bool) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		name := strings.TrimLeft(a, "-")
		if strings.ContainsRune(name, '=') {
			continue
		}
		if !boolFlags[name] && i+1 < len(args) {
			i++
			flags = append(flags, args[i])
		}
	}
	return append(flags, pos...)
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
