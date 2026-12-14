package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"

	"voodoo/internal/drivers/fsclip"
	"voodoo/internal/vdp"
)

func run() error {
	path := flag.String("path", "", "existing file or flat directory (up to 64 entries, 80 KiB total)")
	clipboard := flag.Bool("clipboard", false, "observe Windows clipboard text and sequence")
	write := flag.Bool("write", false, "allow reversible writes to selected plain text sources")
	pipe := flag.String("pipe", "", "local VDP named pipe or Unix socket (default stdio)")
	flag.Parse()
	if flag.NArg() != 0 {
		return errors.New("fsclip: unexpected positional arguments")
	}
	hello, err := vdp.SessionFromEnv()
	if err != nil {
		return err
	}
	driver, err := fsclip.New(*path, *clipboard, *write)
	if err != nil {
		return err
	}
	caps := []vdp.Capability{{Name: vdp.MethodQuery, Version: 1}, {Name: vdp.MethodRead, Version: 1}, {Name: vdp.MethodSubscribe, Version: 1}}
	if *write {
		caps = append(caps, vdp.Capability{Name: vdp.MethodWrite, Version: 1}, vdp.Capability{Name: vdp.MethodRollback, Version: 1})
	}
	if *pipe != "" {
		return vdp.ServePipe(context.Background(), *pipe, hello, driver, caps)
	}
	return vdp.ServeStdio(context.Background(), hello, driver, caps)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
