package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"voodoo/internal/bench"
	"voodoo/internal/pkgmgr"
	"voodoo/internal/runtime"
	"voodoo/internal/session"
	"voodoo/internal/target"
	"voodoo/internal/tui"
	"voodoo/internal/vdp"
	"voodoo/internal/watch"
)

func runTool(ctx context.Context, cmd string, args []string) error {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	var out, id, digest string
	var once, refresh bool
	var n, runs int
	asJSON := fs.Bool("json", false, "emit JSON")
	switch cmd {
	case "top":
		fs.BoolVar(&once, "once", false, "print a single frame")
	case "bench":
		fs.IntVar(&n, "n", 100, "minimum iterations per operation (adaptive timing)")
		fs.IntVar(&runs, "runs", 1, "runs per operation (1..25) for median timing")
		fs.StringVar(&out, "out", "", "Markdown report path")
	case "init":
		fs.StringVar(&id, "id", "", "mod ID (defaults to directory name)")
	case "pack":
		fs.StringVar(&out, "out", "", "new archive path")
		fs.BoolVar(&refresh, "refresh-lock", false, "replace the lock after reviewing local edits")
	case "pull", "verify":
		fs.StringVar(&digest, "sha256", "", "pin the source digest")
	}
	if err := fs.Parse(reorderFlags(args, map[string]bool{"json": true, "once": true, "refresh-lock": true, "help": true, "h": true})); err != nil {
		return err
	}
	want := 0
	switch cmd {
	case "pull":
		want = 2
	case "init", "pack", "verify":
		want = 1
	}
	if fs.NArg() != want {
		return fmt.Errorf("voodoo %s expects %d positional arguments", cmd, want)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	var result any
	var err error
	switch cmd {
	case "version":
		if !*asJSON {
			fmt.Printf("voodoo %s (VDP v%d)\n", target.Version, vdp.Version)
			return nil
		}
		result = map[string]any{"version": target.Version, "vdp": vdp.Version}
	case "top":
		if *asJSON {
			result, err = session.Dashboard(ctx)
			break
		}
		controller := tui.TopController{Snapshot: session.Dashboard, Undo: func(ctx context.Context, a tui.TopAction) error {
			_, err := session.Do(ctx, "undo.mod", session.Request{Target: a.Target, Name: a.Mod})
			return err
		}}
		return controller.Run(ctx, os.Stdin, os.Stdout, once)
	case "bench":
		report, err := bench.RunMedian(ctx, n, runs)
		if err != nil {
			return err
		}
		if out != "" {
			if err = target.AtomicWriteFile(out, []byte(report), 0600); err != nil {
				return err
			}
		}
		if !*asJSON {
			_, err = fmt.Print(report)
			return err
		}
		result = map[string]string{"markdown": report}
	case "init":
		result, err = pkgmgr.Init(ctx, fs.Arg(0), id)
	case "pack":
		if refresh {
			if err := runtime.WriteLock(fs.Arg(0)); err != nil {
				return err
			}
		}
		result, err = pkgmgr.Pack(ctx, fs.Arg(0), out)
	case "verify":
		result, err = pkgmgr.Verify(ctx, pkgmgr.PackageRef{Source: fs.Arg(0), SHA256: digest})
	case "pull":
		result, err = session.Pull(ctx, pkgmgr.PackageRef{Source: fs.Arg(0), SHA256: digest}, fs.Arg(1))
	}
	if err != nil {
		return err
	}
	return writeJSON(result)
}

func runSupervisor(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("watch", flag.ContinueOnError)
	isolated := fs.Bool("isolated", false, "select isolated target")
	lock := fs.Bool("lock", false, "verify and pin each package lock")
	fs.Bool("json", false, "emit JSON")
	var rule watch.WatchRule
	fs.StringVar(&rule.Tab, "tab", "", "unique title or URL fragment stable across restarts")
	fs.IntVar(&rule.PID, "pid", 0, "restrict watch to one PID")
	fs.IntVar(&rule.Port, "port", 0, "explicit loopback debugging port")
	if err := fs.Parse(reorderFlags(args, map[string]bool{"isolated": true, "json": true, "lock": true})); err != nil {
		return err
	}
	r := session.Request{Target: session.TargetKey(fs.Arg(1), *isolated)}
	switch fs.Arg(0) {
	case "start":
		if fs.NArg() < 3 {
			return errors.New("usage: voodoo watch start <app> <package>... [--isolated] [--lock]")
		}
		for _, src := range fs.Args()[2:] {
			path, err := filepath.Abs(src)
			if err != nil {
				return err
			}
			rule.Mods = append(rule.Mods, watch.Mod{Path: path, Locked: *lock})
		}
		r.Config = marshal(rule)
	case "status":
		if fs.NArg() > 2 {
			return errors.New("usage: voodoo watch status [app]")
		}
	case "stop":
		if fs.NArg() != 2 {
			return errors.New("usage: voodoo watch stop <app>")
		}
	case "remove":
		if fs.NArg() != 3 {
			return errors.New("usage: voodoo watch remove <app> <mod-id>")
		}
		r.Name = fs.Arg(2)
	default:
		return errors.New("expected watch start, status, remove or stop")
	}
	data, err := session.Do(ctx, "watch."+fs.Arg(0), r)
	if err != nil {
		return err
	}
	return writeJSON(data)
}

func supervisorArgs(args []string) bool {
	for _, s := range args {
		if strings.HasPrefix(s, "-") {
			continue
		}
		return s == "start" || s == "stop" || s == "status" || s == "remove"
	}
	return false
}

func writeReport(out string, data json.RawMessage) error {
	if out == "" {
		return writeJSON(data)
	}
	if err := target.AtomicWriteFile(out, append(data, '\n'), 0600); err != nil {
		return err
	}
	return writeJSON(map[string]string{"file": out})
}
