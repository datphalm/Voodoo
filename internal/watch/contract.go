package watch

import (
	"context"
	"time"
)

type Mod struct {
	ID       string `json:"id"`
	Path     string `json:"path"`
	Priority int32  `json:"priority"`
	Locked   bool   `json:"locked"`
}

type WatchRule struct {
	Target string `json:"target"`
	Tab    string `json:"tab,omitempty"`
	PID    int    `json:"pid,omitempty"`
	Port   int    `json:"port,omitempty"`
	Mods   []Mod  `json:"mods"`
}

type WatchState struct {
	Rule       WatchRule `json:"rule"`
	Status     string    `json:"status"`
	Instance   string    `json:"instance,omitempty"`
	Generation uint64    `json:"generation"`
	LastError  string    `json:"lastError,omitempty"`
}

type WatchEvent struct {
	At    time.Time  `json:"at"`
	State WatchState `json:"state"`
}

// Probe returns a stable identity for a ready target and an empty ID on exit.
type ReattachSupervisor struct {
	Probe  func(context.Context, WatchRule) (string, error)
	Apply  func(context.Context, WatchRule, Mod) error
	Undo   func(context.Context, WatchRule, Mod) error
	Notify func(WatchEvent)
}
