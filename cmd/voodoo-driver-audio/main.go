package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"math"
	"os"
	"os/signal"
	"time"

	"voodoo/internal/drivers/audio"
	"voodoo/internal/vdp"
)

func run(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("voodoo-driver-audio", flag.ContinueOnError)
	var cfg audio.Config
	pid := flags.Uint64("pid", 0, "limit to one process ID")
	pipe := flags.String("pipe", "", "local VDP pipe name (default stdio)")
	flags.BoolVar(&cfg.AllowWrite, "allow-write", false, "permit reversible volume and mute changes for --pid")
	flags.Float64Var(&cfg.Threshold, "threshold", .5, "peak crossing threshold (0,1]")
	flags.DurationVar(&cfg.Interval, "interval", 100*time.Millisecond, "peak sampling period (20ms..10s)")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *pid > math.MaxUint32 || flags.NArg() != 0 || cfg.Threshold == 0 || cfg.Interval == 0 {
		return errors.New("audio: invalid arguments")
	}
	cfg.PID = uint32(*pid)
	hello, err := vdp.SessionFromEnv()
	if err != nil {
		return err
	}
	p, err := audio.New(cfg)
	if err != nil {
		return err
	}
	caps := []vdp.Capability{
		{Name: vdp.MethodQuery, Version: 1}, {Name: vdp.MethodRead, Version: 1},
		{Name: vdp.MethodSubscribe, Version: 1}, {Name: vdp.MethodUnsubscribe, Version: 1},
	}
	if cfg.AllowWrite {
		caps = append(caps, vdp.Capability{Name: vdp.MethodWrite, Version: 1}, vdp.Capability{Name: vdp.MethodRollback, Version: 1})
	}
	if *pipe != "" {
		return vdp.ServePipe(ctx, *pipe, hello, p, caps)
	}
	return vdp.ServeStdio(ctx, hello, p, caps)
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil && !errors.Is(err, flag.ErrHelp) && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
