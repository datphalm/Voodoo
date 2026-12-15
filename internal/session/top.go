package session

import (
	"context"
	"encoding/json"
	"maps"
	goruntime "runtime"
	"slices"
	"time"

	"voodoo/internal/sidecar"
	"voodoo/internal/tui"
)

func (h *host) dashboard() tui.DashboardSnapshot {
	out := tui.DashboardSnapshot{Goroutines: goruntime.NumGoroutine(), Handles: handleCount(), Targets: []tui.Target{}}
	active := map[string]int{}
	for _, t := range h.targets() {
		active[t.ID] = t.PID
	}
	for key, w := range h.work {
		active[key] = w.session.PID
	}
	for _, key := range slices.Sorted(maps.Keys(active)) {
		t := tui.Target{ID: key, PID: active[key]}
		if w := h.work[key]; w != nil {
			t.Drivers = slices.Sorted(maps.Keys(w.vdp))
			for _, m := range w.mods.Mods() {
				t.Mods = append(t.Mods, m.ID)
				for _, installed := range w.driverMods {
					if installed.id == m.ID && installed.client == w.vdp[installed.provider] {
						t.DriverMods = append(t.DriverMods, tui.DriverMod{Driver: installed.provider, Backend: installed.backend, Mod: m.ID})
						break
					}
				}
			}
			w.eventMu.Lock()
			for _, e := range w.trace[max(0, len(w.trace)-12):] {
				e.Data, e.Diff = nil, nil
				out.Events = append(out.Events, e)
			}
			w.eventMu.Unlock()
		}
		out.Targets = append(out.Targets, t)
	}
	for _, key := range slices.Sorted(maps.Keys(h.watches)) {
		out.Watches = append(out.Watches, h.watches[key].State())
	}
	return out
}

func Dashboard(ctx context.Context) (tui.DashboardSnapshot, error) {
	start := time.Now()
	info, _ := sidecar.Active(ctx)
	var out tui.DashboardSnapshot
	if info == nil {
		for _, t := range (&host{}).targets() {
			out.Targets = append(out.Targets, tui.Target{ID: t.ID, PID: t.PID})
		}
		return out, ctx.Err()
	}
	b, err := sidecar.Call(ctx, info, "top", Request{})
	if err == nil {
		err = json.Unmarshal(b, &out)
	}
	out.Latency = time.Since(start)
	return out, err
}
