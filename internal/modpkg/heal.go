package modpkg

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/target"
)

type HealOptions struct {
	Deep          bool
	Source        string
	AppQuery      string
	Target        string
	Duration      time.Duration
	IncludePrompt bool
	Attach        target.AttachOptions
}

type AnchorCheck struct {
	Structural string   `json:"structural,omitempty"`
	Kind       string   `json:"kind"`
	Target     string   `json:"target"`
	OK         bool     `json:"ok"`
	Detail     string   `json:"detail,omitempty"`
	Candidates []string `json:"candidates,omitempty"`
}

type HealReport struct {
	Status       string                `json:"status"`
	Mod          ModMeta               `json:"mod"`
	ManifestPath string                `json:"manifestPath"`
	EntryPath    string                `json:"entryPath"`
	AppID        string                `json:"appId"`
	Isolated     bool                  `json:"isolated,omitempty"`
	PID          int                   `json:"pid,omitempty"`
	Port         int                   `json:"port"`
	Page         target.CDPTarget      `json:"page"`
	ModActive    bool                  `json:"modActive"`
	Checks       []AnchorCheck         `json:"checks"`
	MissingCount int                   `json:"missingCount"`
	Exceptions   []target.ConsoleEntry `json:"exceptions,omitempty"`
	RepairPrompt string                `json:"repairPrompt,omitempty"`
	ElapsedMs    float64               `json:"elapsedMs"`
}

func Heal(ctx context.Context, drv target.Driver, resolve func(context.Context, string) (target.App, error), opts HealOptions) (*HealReport, error) {
	start := time.Now()
	loaded, appQuery, attachOpts, err := resolveHealInputs(ctx, drv, opts)
	if err != nil {
		return nil, err
	}
	app, err := resolve(ctx, appQuery)
	if err != nil {
		return nil, err
	}

	dur := opts.Duration
	if dur <= 0 {
		dur = 500 * time.Millisecond
	}
	insp, err := drv.Inspect(ctx, app, target.InspectOptions{
		DOM:      true,
		Globals:  true,
		Modules:  true,
		Console:  true,
		Depth:    4,
		Duration: dur,
		Target:   opts.Target,
		Attach:   attachOpts,
	})
	if err != nil {
		return nil, err
	}

	var checks []AnchorCheck
	anc := loaded.Manifest.Anchors
	if len(anc.Selectors)+len(anc.Globals)+len(anc.Bridges) > 0 {
		checks, err = evalAnchorChecks(ctx, drv, app, opts.Target, attachOpts, anc)
		if err != nil {
			return nil, fmt.Errorf("anchor diagnostic eval failed: %w", err)
		}
		if opts.Deep {
			checks, err = deepChecks(ctx, loaded.Manifest.Mod.ID, app.ID, insp, anc, checks)
			if err != nil {
				return nil, fmt.Errorf("deep anchor comparison: %w", err)
			}
		}
		if insp.Runtime != nil && len(insp.Runtime.Bridges) > 0 {
			enrichBridgeCandidates(checks, insp.Runtime.Bridges)
		}
	}

	missing := 0
	for _, c := range checks {
		if !c.OK {
			missing++
		}
	}

	exceptions := collectModExceptions(insp.Console, loaded.Manifest.Mod.ID, loaded.EntryPath)
	modActive := insp.Runtime != nil && insp.Runtime.Voodoo != nil && insp.Runtime.Voodoo.Active
	if session, ok := target.LoadSessions()[target.SessionKey(app.ID, insp.Isolated)]; ok && session.Managed {
		modActive = false
		for _, record := range target.LoadAppliedMods() {
			if record.AppID == app.ID && record.Isolated == insp.Isolated && record.ModID == loaded.Manifest.Mod.ID {
				modActive = true
				break
			}
		}
	}
	status := "healthy"
	if missing > 0 || len(exceptions) > 0 {
		status = "broken"
	}

	rep := &HealReport{
		Status:       status,
		Mod:          loaded.Manifest.Mod,
		ManifestPath: loaded.ManifestPath,
		EntryPath:    loaded.EntryPath,
		AppID:        app.ID,
		Isolated:     insp.Isolated,
		PID:          insp.PID,
		Port:         insp.Port,
		Page:         insp.Page,
		ModActive:    modActive,
		Checks:       checks,
		MissingCount: missing,
		Exceptions:   exceptions,
		ElapsedMs:    float64(time.Since(start).Microseconds()) / 1000.0,
	}
	if status == "broken" || opts.IncludePrompt {
		rep.RepairPrompt = buildRepairPrompt(rep, insp.Runtime)
	}
	return rep, nil
}

func resolveHealInputs(ctx context.Context, drv target.Driver, opts HealOptions) (*LoadedMod, string, target.AttachOptions, error) {
	attach := opts.Attach
	src := strings.TrimSpace(opts.Source)
	appQuery := strings.TrimSpace(opts.AppQuery)

	if appQuery != "" && isValidModID(src) {
		for _, rec := range target.LoadAppliedMods() {
			if rec.ModID == src && strings.EqualFold(rec.AppID, appQuery) && rec.ManifestPath != "" {
				src = rec.ManifestPath
				if !attach.Isolated && rec.Isolated {
					attach.Isolated = true
				}
				break
			}
		}
	}

	loaded, err := Load(ctx, src, nil)
	if err != nil {
		return nil, "", attach, err
	}

	if appQuery == "" {
		var best *target.AppliedMod
		for _, rec := range target.LoadAppliedMods() {
			if rec.ModID != loaded.Manifest.Mod.ID {
				continue
			}
			if attach.Isolated && !rec.Isolated {
				continue
			}
			r := rec
			if best == nil || (rec.Isolated == attach.Isolated && best.Isolated != attach.Isolated) || r.AppliedAt.After(best.AppliedAt) {
				best = &r
			}
		}
		if best != nil {
			appQuery = best.AppID
			if !attach.Isolated && best.Isolated {
				attach.Isolated = true
			}
		}
	}

	if appQuery == "" {
		var explicit []string
		for _, t := range loaded.Manifest.Mod.Targets {
			if t != "*" {
				explicit = append(explicit, t)
			}
		}
		if len(explicit) == 1 {
			appQuery = explicit[0]
		} else {
			apps, scanErr := drv.Scan(ctx)
			if scanErr == nil {
				var runningMatch []target.App
				for _, a := range apps {
					if len(a.Running) > 0 && loaded.Manifest.MatchesApp(a) {
						runningMatch = append(runningMatch, a)
					}
				}
				if len(runningMatch) == 1 {
					appQuery = runningMatch[0].ID
				}
			}
		}
	}

	if appQuery == "" {
		return nil, "", attach, fmt.Errorf("specify target app to heal: voodoo heal %s <app>", opts.Source)
	}
	return loaded, appQuery, attach, nil
}

func evalAnchorChecks(ctx context.Context, drv target.Driver, app target.App, pageFilter string, attach target.AttachOptions, anc Anchors) ([]AnchorCheck, error) {
	ancJSON, err := json.Marshal(anc)
	if err != nil {
		return nil, err
	}
	expr := fmt.Sprintf(anchorProbeJS, string(ancJSON))
	res, err := drv.Eval(ctx, app, target.EvalOptions{
		Expression: expr,
		Target:     pageFilter,
		Attach:     attach,
	})
	if err != nil {
		return nil, err
	}
	if len(res.Value) == 0 {
		return nil, nil
	}
	var checks []AnchorCheck
	if err := json.Unmarshal(res.Value, &checks); err != nil {
		return nil, fmt.Errorf("decode anchor check output: %w", err)
	}
	return checks, nil
}

func enrichBridgeCandidates(checks []AnchorCheck, bridges []target.BridgeInfo) {
	for i := range checks {
		if checks[i].Kind != "bridge" || checks[i].OK {
			continue
		}
		seen := make(map[string]bool, len(checks[i].Candidates))
		for _, c := range checks[i].Candidates {
			seen[c] = true
		}
		for _, b := range bridges {
			if !seen[b.Name] && len(checks[i].Candidates) < 5 {
				checks[i].Candidates = append(checks[i].Candidates, b.Name)
				seen[b.Name] = true
			}
		}
	}
}

func collectModExceptions(con *target.ConsoleSummary, modID, entryPath string) []target.ConsoleEntry {
	if con == nil || len(con.Entries) == 0 {
		return nil
	}
	entryBase := strings.ToLower(filepath.Base(entryPath))
	modLower := strings.ToLower(modID)
	var out []target.ConsoleEntry
	for _, e := range con.Entries {
		if e.Level == "exception" {
			out = append(out, e)
			continue
		}
		if e.Level == "error" {
			src := strings.ToLower(e.Source)
			txt := strings.ToLower(e.Text)
			if strings.Contains(src, "voodoo://") || (entryBase != "" && strings.Contains(src, entryBase)) || (modLower != "" && strings.Contains(txt, modLower)) {
				out = append(out, e)
			}
		}
	}
	return out
}

func buildRepairPrompt(rep *HealReport, rt *target.RuntimeSummary) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# Voodoo Mod Diagnostic & Repair Brief\n")
	fmt.Fprintf(&b, "- **Mod**: `%s` v%s (`%s`)\n", rep.Mod.ID, rep.Mod.Version, rep.EntryPath)
	fmt.Fprintf(&b, "- **Manifest**: `%s`\n", rep.ManifestPath)
	fmt.Fprintf(&b, "- **Target**: `%s`", rep.AppID)
	if rep.Isolated {
		b.WriteString(" (`--isolated`)")
	}
	fmt.Fprintf(&b, " | Page: `%s` (%s)\n", rep.Page.Title, rep.Page.URL)
	fmt.Fprintf(&b, "- **Status**: `%s` (missing anchors: %d, runtime exceptions: %d, mod active: %v)\n",
		rep.Status, rep.MissingCount, len(rep.Exceptions), rep.ModActive)

	if rep.MissingCount > 0 {
		b.WriteString("\n## Broken Anchors & Live Candidates\n")
		for _, c := range rep.Checks {
			if c.OK {
				continue
			}
			fmt.Fprintf(&b, "- **[%s]** `%s` — %s\n", c.Kind, c.Target, c.Detail)
			if len(c.Candidates) > 0 {
				fmt.Fprintf(&b, "  - Live candidates: `%s`\n", strings.Join(c.Candidates, "`, `"))
			}
		}
	}

	if len(rep.Exceptions) > 0 {
		b.WriteString("\n## Captured Runtime Exceptions\n")
		for _, ex := range rep.Exceptions {
			fmt.Fprintf(&b, "- `[%s]` %s", ex.Level, ex.Text)
			if ex.Source != "" {
				fmt.Fprintf(&b, " (`%s`)", ex.Source)
			}
			b.WriteByte('\n')
		}
	}

	if rt != nil && (len(rt.Bridges) > 0 || len(rt.Bundlers) > 0) {
		b.WriteString("\n## Live Runtime Context\n")
		for _, br := range rt.Bridges {
			fmt.Fprintf(&b, "- Bridge `%s` (frozen=%v)\n", br.Name, br.Frozen)
		}
		for _, m := range rt.Bundlers {
			fmt.Fprintf(&b, "- Bundler `%s`", m.Kind)
			if m.Global != "" {
				fmt.Fprintf(&b, " global=`%s`", m.Global)
			}
			if m.Root != "" {
				fmt.Fprintf(&b, " root=`%s`", m.Root)
			}
			b.WriteByte('\n')
		}
	}

	isoFlag := ""
	if rep.Isolated {
		isoFlag = " --isolated"
	}
	b.WriteString("\n## Next Steps\n")
	fmt.Fprintf(&b, "1. Update selectors/globals/bridges in `%s` and `%s`.\n", rep.ManifestPath, rep.EntryPath)
	fmt.Fprintf(&b, "2. Re-apply and verify: `voodoo apply %q %s%s` then `voodoo heal %q %s%s`.\n",
		rep.ManifestPath, rep.AppID, isoFlag, rep.ManifestPath, rep.AppID, isoFlag)
	return b.String()
}

const anchorProbeJS = `(() => {
  const anchors = %s;
  const checks = [];
  function stripHash(s) {
    return String(s || "").replace(/[_-][A-Za-z0-9]{4,10}$/, "");
  }
  function tokenize(s) {
    const clean = stripHash(String(s || ""))
      .replace(/([a-z0-9])([A-Z])/g, "$1 $2")
      .toLowerCase();
    const parts = clean.split(/[^a-z0-9]+/);
    const out = [];
    for (let i = 0; i < parts.length; i++) {
      if (parts[i].length >= 2 && out.indexOf(parts[i]) === -1) out.push(parts[i]);
    }
    return out;
  }
  function scoreTokens(aTokens, bText) {
    const bTokens = tokenize(bText);
    const bLower = stripHash(bText).toLowerCase();
    let score = 0;
    for (let i = 0; i < aTokens.length; i++) {
      const t = aTokens[i];
      if (bTokens.indexOf(t) !== -1) score += 4;
      else if (t.length >= 3 && bLower.indexOf(t) !== -1) score += 2;
    }
    return score;
  }
  function buildDomCandidates(sel) {
    const tokens = tokenize(sel);
    const all = document.querySelectorAll("body *");
    const scored = [];
    const seen = new Set();
    const limit = Math.min(all.length, 600);
    for (let i = 0; i < limit; i++) {
      const el = all[i];
      if (el.closest && el.closest("[data-voodoo]")) continue;
      let cand = "";
      let hay = "";
      if (el.id) {
        cand = "#" + el.id;
        hay = el.id;
      } else if (el.getAttribute && el.getAttribute("data-testid")) {
        const tid = el.getAttribute("data-testid");
        cand = el.tagName.toLowerCase() + '[data-testid="' + tid + '"]';
        hay = tid;
      } else if (el.classList && el.classList.length > 0) {
        let bestCls = String(el.classList[0]);
        let bestScore = -1;
        for (let c = 0; c < el.classList.length; c++) {
          const cs = scoreTokens(tokens, String(el.classList[c]));
          if (cs > bestScore) { bestScore = cs; bestCls = String(el.classList[c]); }
        }
        const stem = stripHash(bestCls);
        cand = stem && stem !== bestCls ? el.tagName.toLowerCase() + '[class*="' + stem + '"]' : "." + bestCls;
        hay = bestCls;
      } else if (el.getAttribute && el.getAttribute("role")) {
        const role = el.getAttribute("role");
        cand = el.tagName.toLowerCase() + '[role="' + role + '"]';
        hay = role;
      } else {
        continue;
      }
      if (!cand || seen.has(cand)) continue;
      let s = scoreTokens(tokens, hay);
      const r = el.getBoundingClientRect ? el.getBoundingClientRect() : null;
      if (r && r.width > 0 && r.height > 0) s += 1;
      if (el.id) s += 1;
      if (s <= 1 && tokens.length > 0) continue;
      seen.add(cand);
      scored.push({ cand: cand, s: s });
    }
    scored.sort(function (a, b) { return b.s - a.s; });
    if (scored.length === 0 && document.body) {
      const ch = document.body.children || [];
      for (let i = 0; i < ch.length && scored.length < 5; i++) {
        const el = ch[i];
        if (el.id) scored.push({ cand: "#" + el.id, s: 1 });
        else if (el.classList && el.classList.length > 0) scored.push({ cand: el.tagName.toLowerCase() + "." + el.classList[0], s: 1 });
      }
    }
    return scored.slice(0, 5).map(function (x) { return x.cand; });
  }
  const winNames = Object.getOwnPropertyNames(window).filter(function (k) {
    return k !== "__voodoo" && !/^\d+$/.test(k) && !k.startsWith("webkit");
  });
  function buildGlobalCandidates(target, onlyObjects) {
    const tokens = tokenize(target);
    const scored = [];
    for (let i = 0; i < winNames.length; i++) {
      const k = winNames[i];
      let val;
      try { val = window[k]; } catch (_) { continue; }
      const t = val === null ? "null" : typeof val;
      if (onlyObjects && t !== "object" && t !== "function") continue;
      let s = scoreTokens(tokens, k);
      if (s === 0) continue;
      if (t === "object" || t === "function") s += 1;
      scored.push({ label: onlyObjects ? k : (k + " (" + t + ")"), s: s });
    }
    scored.sort(function (a, b) { return b.s - a.s; });
    return scored.slice(0, 5).map(function (x) { return x.label; });
  }
  const selectors = Array.isArray(anchors.selectors) ? anchors.selectors : [];
  for (let i = 0; i < selectors.length; i++) {
    const sel = selectors[i];
    try {
      const list = document.querySelectorAll(sel);
      if (list.length > 0) {
        const first = list[0];
        let desc = "<" + first.tagName.toLowerCase() + (first.id ? "#" + first.id : "") + ">";
        checks.push({ kind: "selector", target: sel, ok: true, detail: "matched " + list.length + " (" + desc + ")" });
      } else {
        checks.push({ kind: "selector", target: sel, ok: false, detail: "matched 0 elements", candidates: buildDomCandidates(sel) });
      }
    } catch (err) {
      checks.push({ kind: "selector", target: sel, ok: false, detail: "invalid selector: " + String(err && err.message ? err.message : err), candidates: buildDomCandidates(sel) });
    }
  }
  const globals = Array.isArray(anchors.globals) ? anchors.globals : [];
  for (let i = 0; i < globals.length; i++) {
    const path = globals[i];
    const segs = String(path).split(".");
    let cur = window;
    let found = true;
    for (let j = 0; j < segs.length; j++) {
      try {
        if (cur == null || !(segs[j] in Object(cur)) || cur[segs[j]] === undefined) { found = false; break; }
        cur = cur[segs[j]];
      } catch (_) { found = false; break; }
    }
    if (found) {
      checks.push({ kind: "global", target: path, ok: true, detail: "present (" + (Array.isArray(cur) ? "array" : typeof cur) + ")" });
    } else {
      checks.push({ kind: "global", target: path, ok: false, detail: "undefined on window", candidates: buildGlobalCandidates(segs[0], false) });
    }
  }
  const bridges = Array.isArray(anchors.bridges) ? anchors.bridges : [];
  for (let i = 0; i < bridges.length; i++) {
    const name = bridges[i];
    let val;
    let ok = false;
    try { val = window[name]; ok = val != null && (typeof val === "object" || typeof val === "function"); } catch (_) {}
    if (ok) {
      let keys = [];
      try { keys = Object.keys(val); } catch (_) {}
      checks.push({ kind: "bridge", target: name, ok: true, detail: "present (" + keys.length + " keys, frozen=" + Object.isFrozen(val) + ")" });
    } else {
      checks.push({ kind: "bridge", target: name, ok: false, detail: "bridge missing on window", candidates: buildGlobalCandidates(name, true) });
    }
  }
  return checks;
})()`
