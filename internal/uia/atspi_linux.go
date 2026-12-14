package uia

import (
	"context"
	"errors"
	"fmt"
	"os"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/platform/dbuswire"
)

func open(opts Options) (func(context.Context, context.Context) ([]graph.Node, error), func(), error) {
	if opts.HWND != 0 {
		return nil, nil, errors.New("AT-SPI requires a PID instead of HWND")
	}
	var bus *dbuswire.Bus
	release := func() {
		if bus != nil {
			_ = bus.Close()
			bus = nil
		}
	}
	return func(ctx, stop context.Context) ([]graph.Node, error) {
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		defer context.AfterFunc(stop, cancel)()
		if bus == nil {
			var err error
			bus, err = dbuswire.Dial(ctx, os.Getenv("DBUS_SESSION_BUS_ADDRESS"), os.Getenv("AT_SPI_BUS_ADDRESS"), os.Geteuid())
			if err != nil {
				return nil, fmt.Errorf("AT-SPI unavailable. Check desktop accessibility and the D-Bus session (%w)", err)
			}
		}
		nodes, err := bus.Tree(ctx, opts.ID, opts.PID, opts.Depth, opts.Limit)
		if err != nil {
			release()
		}
		return nodes, err
	}, release, nil
}
