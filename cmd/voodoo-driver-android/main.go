package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"voodoo/internal/drivers/android"
	"voodoo/internal/vdp"
)

func run() error {
	addr := flag.String("adb", android.DefaultAddress, "local ADB server address")
	serial := flag.String("serial", "", "authorized test device (default lists devices only)")
	pkg := flag.String("package", "", "authorized test app package")
	input := flag.Bool("allow-input", false, "allow reversible checkbox and switch input")
	pipe := flag.String("pipe", "", "VDP named pipe or Unix socket (default stdio)")
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("android: unexpected arguments")
	}
	h, err := vdp.SessionFromEnv()
	if err != nil {
		return err
	}
	d, err := android.New(*addr, *serial, *pkg, *input)
	if err != nil {
		return err
	}
	caps := []vdp.Capability{{Name: vdp.MethodQuery, Version: 1}}
	if *serial != "" {
		caps = append(caps, vdp.Capability{Name: vdp.MethodRead, Version: 1})
	}
	if *input {
		for _, name := range []string{vdp.MethodWrite, vdp.MethodInvoke, vdp.MethodRollback} {
			caps = append(caps, vdp.Capability{Name: name, Version: 1})
		}
	}
	if *pipe != "" {
		return vdp.ServePipe(context.Background(), *pipe, h, d, caps)
	}
	return vdp.ServeStdio(context.Background(), h, d, caps)
}

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
