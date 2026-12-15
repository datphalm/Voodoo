package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"voodoo/internal/cdp"
	"voodoo/internal/chromium"
	"voodoo/internal/session"
	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

type check struct {
	Name   string `json:"name"`
	Status string `json:"status"`
	Detail string `json:"detail"`
	Fix    string `json:"fix,omitempty"`
}

// Keep the redacted session report intact for existing scripts. New checks
// include only fixed labels, counts, known driver names and loopback ports.
func runDoctor(ctx context.Context, asJSON, human bool, out string) error {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	dir := dataCheck(target.DataDir())
	var sessions map[string]target.Session
	var data json.RawMessage
	var err error
	if dir.Status == "error" {
		// Do not load session files, probe saved listeners or open the WAL
		// through a rejected data directory.
		data = marshal(map[string]any{
			"version": target.Version, "go": runtime.Version(), "platform": runtime.GOOS + "/" + runtime.GOARCH,
			"wal": "skipped", "sidecar": nil, "sessions": map[string]any{}, "mods": map[string]string{},
		})
	} else {
		data, err = session.Doctor(ctx)
		if err != nil {
			return err
		}
		sessions = target.LoadSessions()
	}
	var report map[string]json.RawMessage
	if err := json.Unmarshal(data, &report); err != nil {
		return err
	}
	var status sidecarHealth
	var wal string
	if err := json.Unmarshal(report["sidecar"], &status); err != nil {
		return err
	}
	if raw := report["wal"]; raw != nil {
		if err := json.Unmarshal(raw, &wal); err != nil {
			return err
		}
	}
	checks := []check{{"version", "ok", "voodoo " + target.Version + " · " + runtime.Version() + " · " + runtime.GOOS + "/" + runtime.GOARCH, ""}}
	exe, _ := os.Executable()
	checks = append(checks, pathCheck(exe), receiptCheck(exe), dir)
	checks = append(checks, platformChecks(ctx)...)
	apps, scanErr := chromium.New().Scan(ctx)
	checks = append(checks, browserChecks(ctx, apps, scanErr, sessions)...)
	if dir.Status == "error" {
		for _, name := range []string{"Sidecar", "WAL"} {
			checks = append(checks, check{name, "idle", "Skipped because the data directory failed its check", dir.Fix})
		}
	} else {
		checks = append(checks, sidecarCheck(status, sidecar.DefaultPort), walCheck(wal))
	}
	checks = append(checks, driverChecks(filepath.Dir(exe))...)
	checks = append(checks, sdkChecks()...)
	checks = append(checks, fixtureChecks()...)
	if out == "" && !asJSON {
		if info, err := os.Stdout.Stat(); human || err == nil && info.Mode()&os.ModeCharDevice != 0 {
			return printChecks(os.Stdout, checks)
		}
	}
	report["checks"] = marshal(checks)
	if out == "" {
		return writeJSON(report)
	}
	data, err = json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	if err := target.AtomicWriteFile(out, data, 0600); err != nil {
		return err
	}
	return writeJSON(map[string]string{"report": out})
}

func printChecks(w io.Writer, checks []check) error {
	for _, c := range checks {
		if _, err := fmt.Fprintf(w, "%-11s %-17s %s\n", c.Status, c.Name, c.Detail); err != nil {
			return err
		}
		if c.Fix != "" {
			if _, err := fmt.Fprintf(w, "%30s%s\n", "", c.Fix); err != nil {
				return err
			}
		}
	}
	return nil
}

func walCheck(state string) check {
	switch state {
	case "verified":
		return check{"WAL", "ok", "CRC32 and HMAC verified", ""}
	case "absent":
		return check{"WAL", "idle", "No journal yet", ""}
	default:
		return check{"WAL", "error", "Could not verify journal integrity", "Retry when idle. If it persists, preserve the journal and key privately before recovery."}
	}
}

// Other fields can contain redacted strings even for originally numeric
// values, e.g. a room count with a sensitive room name.
type sidecarHealth struct {
	Running bool
	Port    int
}

func sidecarCheck(s sidecarHealth, port int) check {
	if s.Running && s.Port > 0 && s.Port <= 65535 {
		return check{"Sidecar", "ok", fmt.Sprintf("Responding on 127.0.0.1:%d", s.Port), ""}
	}
	if _, err := os.Lstat(filepath.Join(target.DataDir(), "sidecar.json")); !errors.Is(err, os.ErrNotExist) {
		return check{"Sidecar", "warn", "Saved Sidecar did not respond", "Check voodoo sidecar status and restart with voodoo sidecar start when idle."}
	}
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return check{"Sidecar", "warn", addr + " unavailable", "Use voodoo sidecar start to try an automatic fallback port."}
	}
	ln.Close()
	return check{"Sidecar", "idle", addr + " available", "Run voodoo sidecar start when needed."}
}

func browserChecks(ctx context.Context, apps []target.App, scanErr error, sessions map[string]target.Session) []check {
	var browsers []string
	ports := make(map[int]bool)
	for _, app := range apps {
		switch app.ID {
		case "chrome", "chromium", "brave", "edge":
			browsers = append(browsers, app.ID)
			for _, proc := range app.Running {
				if proc.Isolated && proc.CDPPort > 0 {
					ports[proc.CDPPort] = true
				}
			}
		}
	}
	browser := check{"Chromium", "ok", strings.Join(browsers, ", "), ""}
	if scanErr != nil {
		browser = check{"Chromium", "warn", "Discovery incomplete", "Retry voodoo scan in your desktop session."}
	} else if len(browsers) == 0 {
		browser = check{"Chromium", "warn", "No supported browser found", "Install Google Chrome, Edge or Brave, then run voodoo scan."}
	}
	// Only probe known browser ports and saved sessions still owned by
	// their original listener. Never follow a URL from a session file.
	stale := 0
	if len(sessions) != 0 {
		listeners := cdp.Listeners()
		for _, s := range sessions {
			if s.PID > 0 && listeners[s.Port] == s.PID {
				ports[s.Port] = true
			} else {
				stale++
			}
		}
	}
	reachable := 0
	for port := range ports {
		if ctx.Err() != nil {
			break
		}
		if port > 0 && port <= 65535 && cdp.Alive(port) {
			reachable++
		}
	}
	debug := check{"CDP", "idle", "No attached browser", "Use voodoo attach <app> --isolated when needed."}
	if len(ports) != 0 || len(sessions) != 0 {
		debug = check{"CDP", "ok", fmt.Sprintf("%d loopback endpoints reachable", reachable), ""}
		if stale != 0 || reachable != len(ports) {
			debug = check{"CDP", "warn", fmt.Sprintf("%d reachable, %d unavailable or stale", reachable, stale+len(ports)-reachable), "Run voodoo scan and reattach the affected app."}
		}
	}
	return []check{browser, debug}
}
