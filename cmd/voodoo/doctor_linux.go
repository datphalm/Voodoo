package main

import (
	"context"
	"os"
	"time"

	"voodoo/internal/platform/dbuswire"
)

func platformChecks(ctx context.Context) []check {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	access := check{"AT-SPI", "ok", "Accessibility bus connected", ""}
	bus, err := dbuswire.Dial(ctx, os.Getenv("DBUS_SESSION_BUS_ADDRESS"), os.Getenv("AT_SPI_BUS_ADDRESS"), os.Geteuid())
	if err != nil {
		access = check{"AT-SPI", "warn", "Accessibility bus unavailable", "Enable desktop accessibility and run in the desktop user's D-Bus session."}
	} else {
		bus.Close()
	}
	return []check{access, windowsOnly()}
}
