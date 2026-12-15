package tui

import (
	"context"
	"time"

	"voodoo/internal/graph"
	"voodoo/internal/watch"
)

type Target struct {
	ID         string      `json:"id"`
	PID        int         `json:"pid,omitempty"`
	Drivers    []string    `json:"drivers,omitempty"`
	Mods       []string    `json:"mods,omitempty"`
	DriverMods []DriverMod `json:"driverMods,omitempty"`
}

type DriverMod struct {
	Driver  string `json:"driver"`
	Backend string `json:"backend"`
	Mod     string `json:"mod"`
}

type DashboardSnapshot struct {
	Targets    []Target           `json:"targets"`
	Watches    []watch.WatchState `json:"watches,omitempty"`
	Events     []graph.Event      `json:"events,omitempty"`
	Latency    time.Duration      `json:"latency"`
	Handles    int                `json:"handles,omitempty"`
	Goroutines int                `json:"goroutines,omitempty"`
}

type TopAction struct {
	Target string `json:"target"`
	Mod    string `json:"mod"`
}

type TopController struct {
	Snapshot func(context.Context) (DashboardSnapshot, error)
	Undo     func(context.Context, TopAction) error
}
