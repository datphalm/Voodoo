package cdp

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"voodoo/internal/target"
)

// Reconnect only follows the original executable and profile. The observer
// never launches an app or borrows a different process's debugging endpoint.
func Reconnect(ctx context.Context, base target.Session, pid, port int, tab string) (target.Session, error) {
	key := target.SessionKey(base.AppID, base.Isolated)
	saved := target.LoadSessions()[key]
	if port == 0 {
		port = base.Port
		if saved.Port > 0 && saved.ExePath == base.ExePath && saved.UserDataDir == base.UserDataDir {
			port = saved.Port
		}
	}
	owner := ListenerPID(port)
	if owner == 0 || pid != 0 && pid != owner {
		return target.Session{}, nil
	}
	version, err := fetchCDPVersion(ctx, port)
	if err != nil {
		return target.Session{}, err
	}
	if owner != base.PID || version.WebSocketDebuggerURL != base.BrowserWSURL {
		procs, err := Processes()
		if err != nil {
			return target.Session{}, err
		}
		if !slices.ContainsFunc(procs, func(p Process) bool {
			return p.PID == owner && strings.EqualFold(filepath.Clean(p.ExePath), filepath.Clean(base.ExePath))
		}) {
			return target.Session{}, errors.New("watch executable changed")
		}
		if base.Isolated {
			dir := FlagValue(CommandLine(owner), "--user-data-dir=")
			if dir == "" || !strings.EqualFold(filepath.Clean(dir), filepath.Clean(base.UserDataDir)) {
				return target.Session{}, errors.New("watch profile changed")
			}
		} else if saved.PID != owner || saved.BrowserWSURL != version.WebSocketDebuggerURL {
			return target.Session{}, errors.New("reattach the non-isolated target to confirm ownership")
		}
	}
	pages, err := fetchCDPTargets(ctx, port)
	if err != nil {
		return target.Session{}, err
	}
	res := target.AttachResult{AppID: base.AppID, Isolated: base.Isolated, Targets: pages, BrowserWSURL: version.WebSocketDebuggerURL}
	if err = SelectTab(ctx, &res, target.AttachOptions{Tab: tab}, false); err != nil {
		return target.Session{}, fmt.Errorf("watch: %w", err)
	}
	base.PID, base.Port, base.BrowserWSURL, base.TabID = owner, port, version.WebSocketDebuggerURL, res.Targets[0].ID
	if owner != saved.PID || base.BrowserWSURL != saved.BrowserWSURL {
		base.KeeperToken, base.KeeperAddr, base.KeeperClaim, base.ScriptPath, base.KeeperPID, base.Managed = "", "", "", "", 0, false
		if err := target.SaveSession(base); err != nil {
			return target.Session{}, err
		}
	}
	return base, nil
}
