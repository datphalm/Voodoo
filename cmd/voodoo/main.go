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
  voodoo attach <app-or-path> [--port N] [--relaunch] [--isolated] [--timeout 15s] [--json] [-- args...]`)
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

func runAttach(ctx context.Context, drv target.Driver, args []string) error {
	reordered, passthrough := splitPassthrough(args)
	fs := flag.NewFlagSet("attach", flag.ContinueOnError)
	port := fs.Int("port", 0, "CDP port (default auto 9222-9299)")
	relaunch := fs.Bool("relaunch", false, "gracefully close running instance and relaunch with CDP")
	isolated := fs.Bool("isolated", false, "launch side-by-side with isolated user data dir")
	timeout := fs.Duration("timeout", 15*time.Second, "CDP attach timeout")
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

	res, err := drv.Attach(ctx, app, target.AttachOptions{
		Port:      *port,
		Relaunch:  *relaunch,
		Isolated:  *isolated,
		Timeout:   *timeout,
		ExtraArgs: passthrough,
	})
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
