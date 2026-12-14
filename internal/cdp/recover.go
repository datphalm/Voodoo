package cdp

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"voodoo/internal/journal"
	"voodoo/internal/target"
)

type pageReceipt struct {
	Endpoint string
	Port     int
	Tab      string
	Key      string
}

// Retain only a digest of the browser's unguessable endpoint. A new listener
// on the same port must never inherit a previous browser's undo requests.
func ClaimPage(ctx context.Context, s target.Session, tab, kind, key string) (string, error) {
	if s.PID <= 0 || s.Port <= 0 || s.Port > 65535 || s.BrowserWSURL == "" || tab == "" && kind != "mods" {
		return "", errors.New("missing page identity")
	}
	b, _ := json.Marshal(pageReceipt{SHA256([]byte(s.BrowserWSURL)), s.Port, tab, key})
	id := rand.Text()
	wal := journal.Default()
	return id, wal.Claim(ctx, journal.ResourceClaim{ID: id, Kind: kind, Target: target.SessionKey(s.AppID, s.Isolated), PID: s.PID, Receipt: b})
}

func (p *Page) Track(ctx context.Context, s target.Session) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed || p.claim != "" {
		return errors.New("page closed or already tracked")
	}
	id, err := ClaimPage(ctx, s, p.Target.ID, "graph", p.key)
	if err == nil {
		p.claim = id
	}
	return err
}

func ownedTeardown(claim string) string {
	if claim == "" {
		return teardownExpr
	}
	id, _ := json.Marshal(claim)
	return "window.__voodoo?.owner === " + string(id) + " ? (" + teardownExpr + ") : 0"
}

func RecoverPage(ctx context.Context, claim journal.ResourceClaim, restore func(context.Context, func(context.Context, string) (json.RawMessage, error), string) error) error {
	var rec pageReceipt
	if claim.ID == "" || json.Unmarshal(claim.Receipt, &rec) != nil || rec.Port < 1 || rec.Port > 65535 || claim.PID <= 0 || len(rec.Endpoint) != 64 || rec.Tab == "" && claim.Kind != "mods" {
		return errors.New("invalid page receipt")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	owner := ListenerPID(rec.Port)
	if owner == 0 && Alive(rec.Port) {
		return errors.New("cannot verify ownership of live debugging port")
	}
	if owner == claim.PID {
		version, err := fetchCDPVersion(ctx, rec.Port)
		if err != nil {
			return err
		}
		if SHA256([]byte(version.WebSocketDebuggerURL)) != rec.Endpoint {
			return nil
		}
		client, err := DialCDP(ctx, version.WebSocketDebuggerURL)
		if err != nil {
			return err
		}
		defer client.Close()
		pages, err := client.targets(ctx)
		if err != nil {
			return err
		}
		for _, info := range pages {
			t := info.asTarget()
			if rec.Tab != "" && rec.Tab != t.ID || !isEligiblePageTarget(t) && !(t.URL == "about:blank" && rec.Tab == t.ID) && !selectedRunner(t, rec.Tab, claim.Target == "chrome:isolated") {
				continue
			}
			sid, err := client.attach(ctx, t.ID)
			if err != nil {
				return err
			}
			eval := func(ctx context.Context, src string) (json.RawMessage, error) {
				var out json.RawMessage
				err := evalScript(ctx, client, sid, src, &out)
				return out, err
			}
			switch claim.Kind {
			case "mods":
				_, err = eval(ctx, ownedTeardown(claim.ID))
			case "graph":
				if !strings.HasPrefix(rec.Key, "__voodooGraph") {
					return errors.New("invalid graph receipt")
				}
				key, _ := json.Marshal(rec.Key)
				_, err = eval(ctx, "("+graphJS+")("+string(key)+", 'close'); delete window["+string(key)+"]")
			default:
				if restore == nil {
					return fmt.Errorf("unsupported page recovery %q", claim.Kind)
				}
				err = restore(ctx, eval, rec.Key)
			}
			client.detach(ctx, sid)
			if err != nil {
				return err
			}
		}
	}
	if claim.Kind == "mods" {
		s := target.LoadSessions()[claim.Target]
		if s.KeeperClaim == claim.ID && s.PID == claim.PID && SHA256([]byte(s.BrowserWSURL)) == rec.Endpoint {
			s.ClearKeeper()
			return target.DeleteAppliedMod(s.AppID, s.Isolated)
		}
	}
	return nil
}

// A dropped websocket says nothing about the lifetime of its browser.
// Reconnect through the signed receipt before discharging uncertain undo.
func finishClaim(id string, uncertain bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	wal := journal.Default()
	if uncertain {
		claims, err := wal.Pending(ctx)
		if err != nil {
			return err
		}
		for _, c := range claims {
			if c.ID == id {
				if err := RecoverPage(ctx, c, nil); err != nil {
					return err
				}
				break
			}
		}
	}
	return wal.Release(ctx, id)
}
