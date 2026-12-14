package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"voodoo/internal/drivers/sysmon"
	"voodoo/internal/vdp"
)

func run() error {
	pipe := flag.String("pipe", "", "VDP named pipe (default stdio)")
	pid := flag.Int("pid", os.Getpid(), "authorized Windows PID (default this driver)")
	interval := flag.Duration("interval", time.Second, "subscription sample interval (100ms..1m)")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("sysmon: unexpected positional arguments")
	}
	h, err := vdp.SessionFromEnv()
	if err != nil {
		return err
	}
	p, err := sysmon.New(*pid, *interval)
	if err != nil {
		return err
	}
	caps := []vdp.Capability{
		{Name: vdp.MethodQuery, Version: 1},
		{Name: vdp.MethodRead, Version: 1},
		{Name: vdp.MethodSubscribe, Version: 1},
	}
	if *pipe != "" {
		return vdp.ServePipe(context.Background(), *pipe, h, p, caps)
	}
	return vdp.ServeStdio(context.Background(), h, p, caps)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
