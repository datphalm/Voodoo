package clone

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"voodoo/internal/sidecar"
	"voodoo/internal/target"
)

type Options struct {
	OutDir   string
	Duration time.Duration
	Target   string
	Attach   target.AttachOptions
}

type Palette struct {
	BG      string `json:"bg"`
	Surface string `json:"surface"`
	FG      string `json:"fg"`
	Muted   string `json:"muted"`
	Accent  string `json:"accent"`
	Border  string `json:"border"`
	Font    string `json:"font"`
}

type Region struct {
	ID    string  `json:"id,omitempty"`
	Tag   string  `json:"tag"`
	Role  string  `json:"role,omitempty"`
	Label string  `json:"label"`
	X     int     `json:"x"`
	Y     int     `json:"y"`
	W     int     `json:"w"`
	H     int     `json:"h"`
	XPct  float64 `json:"xPct"`
	YPct  float64 `json:"yPct"`
	WPct  float64 `json:"wPct"`
	HPct  float64 `json:"hPct"`
}

type Endpoint struct {
	Method   string `json:"method"`
	URL      string `json:"url"`
	Source   string `json:"source"`
	MimeType string `json:"mimeType,omitempty"`
	Status   int    `json:"status,omitempty"`
}

type Blueprint struct {
	AppID      string                 `json:"appId"`
	Name       string                 `json:"name"`
	Version    string                 `json:"version,omitempty"`
	CapturedAt time.Time              `json:"capturedAt"`
	PageTitle  string                 `json:"pageTitle,omitempty"`
	PageURL    string                 `json:"pageUrl"`
	Viewport   [2]int                 `json:"viewport"`
	Palette    Palette                `json:"palette"`
	Regions    []Region               `json:"regions,omitempty"`
	Endpoints  []Endpoint             `json:"endpoints,omitempty"`
	WebSockets []string               `json:"webSockets,omitempty"`
	Runtime    *target.RuntimeSummary `json:"runtime,omitempty"`
	DOM        *target.DOMNode        `json:"dom,omitempty"`
	SidecarURL string                 `json:"sidecarUrl"`
}

type Result struct {
	AppID         string  `json:"appId"`
	Isolated      bool    `json:"isolated,omitempty"`
	OutDir        string  `json:"outDir"`
	BlueprintPath string  `json:"blueprintPath"`
	HTMLPath      string  `json:"htmlPath"`
	JSPath        string  `json:"jsPath"`
	Regions       int     `json:"regions"`
	Endpoints     int     `json:"endpoints"`
	WebSockets    int     `json:"webSockets"`
	ElapsedMs     float64 `json:"elapsedMs"`
}

func Run(ctx context.Context, drv target.Driver, app target.App, opts Options) (*Result, error) {
	start := time.Now()
	dur := opts.Duration
	if dur <= 0 {
		dur = 5 * time.Second
	}
	outDir := strings.TrimSpace(opts.OutDir)
	if outDir == "" {
		outDir = filepath.Join(".", "clone-"+app.ID)
	}
	absOut, err := filepath.Abs(outDir)
	if err != nil {
		return nil, err
	}

	insp, err := drv.Inspect(ctx, app, target.InspectOptions{
		DOM:      true,
		Globals:  true,
		Modules:  true,
		Net:      true,
		Depth:    5,
		Duration: dur,
		Target:   opts.Target,
		Attach:   opts.Attach,
	})
	if err != nil {
		return nil, err
	}

	var probe cloneProbeData
	evalRes, evalErr := drv.Eval(ctx, app, target.EvalOptions{
		Expression: cloneProbeJS,
		Target:     opts.Target,
		Attach:     opts.Attach,
	})
	if evalErr == nil && len(evalRes.Value) > 0 {
		_ = json.Unmarshal(evalRes.Value, &probe)
	}
	normalizeProbe(&probe)

	sidecarURL := fmt.Sprintf("http://127.0.0.1:%d", sidecar.DefaultPort)
	if info, _ := sidecar.Active(ctx); info != nil && info.URL != "" {
		sidecarURL = info.URL
	}

	endpoints := mergeEndpoints(insp.Network, probe.Resources)
	wsURLs := sanitizeWSList(insp.Network)

	var domRoot *target.DOMNode
	if insp.DOM != nil {
		domRoot = stripDOMNode(insp.DOM.Root)
	}
	bp := Blueprint{
		AppID:      app.ID,
		Name:       app.Name,
		Version:    app.Version,
		CapturedAt: time.Now().UTC(),
		PageTitle:  insp.Page.Title,
		PageURL:    redactURL(insp.Page.URL),
		Viewport:   probe.Viewport,
		Palette:    probe.Palette,
		Regions:    probe.Regions,
		Endpoints:  endpoints,
		WebSockets: wsURLs,
		Runtime:    sanitizeRuntime(insp.Runtime),
		DOM:        domRoot,
		SidecarURL: sidecarURL,
	}

	bpBytes, err := json.MarshalIndent(bp, "", "  ")
	if err != nil {
		return nil, err
	}
	bpCompact, err := json.Marshal(bp)
	if err != nil {
		return nil, err
	}

	if err := os.MkdirAll(absOut, 0o755); err != nil {
		return nil, err
	}
	bpPath := filepath.Join(absOut, "blueprint.json")
	htmlPath := filepath.Join(absOut, "index.html")
	jsPath := filepath.Join(absOut, "app.js")

	if err := target.AtomicWriteFile(bpPath, append(bpBytes, '\n'), 0o644); err != nil {
		return nil, err
	}
	if err := target.AtomicWriteFile(htmlPath, []byte(renderHTML(bp, string(bpCompact))), 0o644); err != nil {
		return nil, err
	}
	if err := target.AtomicWriteFile(jsPath, []byte(cloneAppJS), 0o644); err != nil {
		return nil, err
	}

	return &Result{
		AppID:         app.ID,
		Isolated:      insp.Isolated,
		OutDir:        absOut,
		BlueprintPath: bpPath,
		HTMLPath:      htmlPath,
		JSPath:        jsPath,
		Regions:       len(bp.Regions),
		Endpoints:     len(bp.Endpoints),
		WebSockets:    len(bp.WebSockets),
		ElapsedMs:     float64(time.Since(start).Microseconds()) / 1000.0,
	}, nil
}

type cloneProbeData struct {
	Viewport  [2]int   `json:"viewport"`
	Palette   Palette  `json:"palette"`
	Regions   []Region `json:"regions"`
	Resources []string `json:"resources"`
}

func sanitizeCSS(s, fallback string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.ContainsAny(s, ";{}<>\\") {
		return fallback
	}
	return s
}

func normalizeProbe(p *cloneProbeData) {
	if p.Viewport[0] <= 0 {
		p.Viewport[0] = 1280
	}
	if p.Viewport[1] <= 0 {
		p.Viewport[1] = 720
	}
	p.Palette.BG = sanitizeCSS(p.Palette.BG, "#0f1117")
	p.Palette.Surface = sanitizeCSS(p.Palette.Surface, "#171a23")
	p.Palette.FG = sanitizeCSS(p.Palette.FG, "#e6e9ef")
	p.Palette.Muted = sanitizeCSS(p.Palette.Muted, "#9aa4b2")
	p.Palette.Accent = sanitizeCSS(p.Palette.Accent, "#5865f2")
	p.Palette.Border = sanitizeCSS(p.Palette.Border, "#282d3c")
	p.Palette.Font = sanitizeCSS(p.Palette.Font, "system-ui, -apple-system, sans-serif")
}

func mergeEndpoints(netSum *target.NetSummary, resURLs []string) []Endpoint {
	const maxEndpoints = 60
	var out []Endpoint
	seen := make(map[string]bool)

	if netSum != nil {
		for _, r := range netSum.Requests {
			clean := redactURL(r.URL)
			if clean == "" || isLocalNoiseURL(clean) {
				continue
			}
			method := strings.ToUpper(strings.TrimSpace(r.Method))
			if method == "" {
				method = "GET"
			}
			key := method + " " + clean
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, Endpoint{
				Method:   method,
				URL:      clean,
				Source:   "live",
				MimeType: r.MimeType,
				Status:   r.Status,
			})
			if len(out) >= maxEndpoints {
				return out
			}
		}
	}

	for _, raw := range resURLs {
		clean := redactURL(raw)
		if clean == "" || isLocalNoiseURL(clean) {
			continue
		}
		key := "GET " + clean
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, Endpoint{
			Method: "GET",
			URL:    clean,
			Source: "resource",
		})
		if len(out) >= maxEndpoints {
			break
		}
	}
	return out
}

func sanitizeWSList(netSum *target.NetSummary) []string {
	if netSum == nil || len(netSum.WebSockets) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(netSum.WebSockets))
	var out []string
	for _, raw := range netSum.WebSockets {
		if raw == "" || raw == "<pre-existing-ws>" {
			continue
		}
		clean := redactURL(raw)
		if clean == "" || seen[clean] || isLocalNoiseURL(clean) {
			continue
		}
		seen[clean] = true
		out = append(out, clean)
	}
	return out
}

func isLocalNoiseURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	if u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "ws" && u.Scheme != "wss" {
		return true
	}
	return strings.HasPrefix(u.Host, "127.0.0.1:92") || strings.HasPrefix(u.Host, "127.0.0.1:17890")
}

func sanitizeRuntime(rt *target.RuntimeSummary) *target.RuntimeSummary {
	if rt == nil {
		return nil
	}
	cp := *rt
	cp.Voodoo = nil
	return &cp
}

func stripDOMNode(n *target.DOMNode) *target.DOMNode {
	if n == nil {
		return nil
	}
	if n.Attrs != nil && n.Attrs["data-voodoo"] != "" {
		return nil
	}
	out := &target.DOMNode{
		Tag:          n.Tag,
		ID:           n.ID,
		Classes:      append([]string(nil), n.Classes...),
		Rect:         n.Rect,
		MoreChildren: n.MoreChildren,
	}
	if len(n.Attrs) > 0 {
		out.Attrs = make(map[string]string, len(n.Attrs))
		for k, v := range n.Attrs {
			if k == "href" {
				out.Attrs[k] = redactURL(v)
			} else if k == "role" || k == "data-testid" || k == "type" || k == "name" {
				out.Attrs[k] = v
			}
		}
		if len(out.Attrs) == 0 {
			out.Attrs = nil
		}
	}
	for _, ch := range n.Children {
		if stripped := stripDOMNode(ch); stripped != nil {
			out.Children = append(out.Children, stripped)
		}
	}
	return out
}

func redactURL(raw string) string {
	if raw == "" || !strings.ContainsAny(raw, "?#") {
		return raw
	}
	mainPart, frag, hasFrag := strings.Cut(raw, "#")
	if base, q, hasQ := strings.Cut(mainPart, "?"); hasQ {
		mainPart = base + "?" + redactPairs(q)
	}
	if hasFrag && strings.Contains(frag, "=") {
		frag = redactPairs(frag)
	}
	if hasFrag {
		return mainPart + "#" + frag
	}
	return mainPart
}

func redactPairs(rawQuery string) string {
	parts := strings.Split(rawQuery, "&")
	changed := false
	for i, part := range parts {
		k, v, hasEq := strings.Cut(part, "=")
		if !hasEq {
			continue
		}
		dk, err := url.QueryUnescape(k)
		if err != nil {
			dk = k
		}
		lower := strings.ToLower(strings.TrimSpace(dk))
		sensitive := false
		for _, word := range []string{"token", "secret", "key", "auth", "pass", "sig", "ticket", "code", "session", "nonce", "jwt", "bearer"} {
			if strings.Contains(lower, word) {
				sensitive = true
				break
			}
		}
		if sensitive || (len(v) > 48 && !strings.Contains(v, " ")) {
			parts[i] = k + "=<redacted>"
			changed = true
		}
	}
	if !changed {
		return rawQuery
	}
	return strings.Join(parts, "&")
}

func renderHTML(bp Blueprint, compactJSON string) string {
	safeJSON := strings.ReplaceAll(compactJSON, "</", "<\\/")
	title := bp.Name
	if title == "" {
		title = bp.AppID
	}
	escTitle := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;").Replace(title)
	return fmt.Sprintf(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8" />
  <meta name="viewport" content="width=device-width, initial-scale=1" />
  <title>%s — voodoo runtime clone</title>
  <style>
    :root {
      --bg: %s;
      --surface: %s;
      --fg: %s;
      --muted: %s;
      --accent: %s;
      --border: %s;
      --font: %s;
    }
    * { box-sizing: border-box; }
    body {
      margin: 0; background: var(--bg); color: var(--fg); font-family: var(--font);
      font-size: 13px; line-height: 1.45;
    }
    header {
      display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 12px;
      padding: 12px 18px; border-bottom: 1px solid var(--border); background: var(--surface);
    }
    .brand { font-weight: 700; font-size: 15px; display: flex; align-items: center; gap: 8px; }
    .pill {
      font-size: 11px; padding: 2px 8px; border-radius: 999px;
      border: 1px solid var(--border); color: var(--muted);
    }
    .conn { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
    input, button, select {
      background: var(--bg); color: var(--fg); border: 1px solid var(--border);
      border-radius: 6px; padding: 6px 9px; font-size: 12px; font-family: inherit;
    }
    button { cursor: pointer; background: var(--accent); color: #fff; border-color: transparent; font-weight: 600; }
    button.ghost { background: transparent; color: var(--fg); border-color: var(--border); }
    main {
      display: grid; grid-template-columns: repeat(auto-fit, minmax(340px, 1fr));
      gap: 14px; padding: 16px;
    }
    section {
      background: var(--surface); border: 1px solid var(--border); border-radius: 10px;
      padding: 12px; display: flex; flex-direction: column; gap: 10px; min-height: 240px;
    }
    h2 { margin: 0; font-size: 13px; text-transform: uppercase; letter-spacing: 0.06em; color: var(--muted); }
    .stage {
      position: relative; width: 100%%; aspect-ratio: 16 / 9; background: var(--bg);
      border: 1px solid var(--border); border-radius: 8px; overflow: hidden;
    }
    .region {
      position: absolute; border: 1px solid var(--accent); background: rgba(88,101,242,0.12);
      font-size: 10px; padding: 2px 4px; overflow: hidden; white-space: nowrap; text-overflow: ellipsis;
    }
    .list { display: flex; flex-direction: column; gap: 6px; max-height: 220px; overflow: auto; }
    .row {
      display: flex; align-items: center; justify-content: space-between; gap: 8px;
      padding: 6px 8px; border: 1px solid var(--border); border-radius: 6px; background: var(--bg);
      font-family: ui-monospace, SFMono-Regular, Menlo, Consolas, monospace; font-size: 11px;
    }
    .url { overflow: hidden; text-overflow: ellipsis; white-space: nowrap; flex: 1; }
    pre {
      margin: 0; padding: 8px; border-radius: 6px; background: var(--bg); border: 1px solid var(--border);
      max-height: 180px; overflow: auto; font-size: 11px; white-space: pre-wrap; word-break: break-word;
    }
    .bar { display: flex; gap: 6px; flex-wrap: wrap; }
    .bar input { flex: 1; min-width: 120px; }
  </style>
</head>
<body>
  <header>
    <div class="brand">
      <span id="app-title">%s</span>
      <span id="app-meta" class="pill">runtime shell</span>
    </div>
    <div class="conn">
      <input id="sc-url" type="text" placeholder="http://127.0.0.1:17890" aria-label="Sidecar URL" />
      <input id="sc-token" type="password" placeholder="Sidecar token" autocomplete="off" aria-label="Sidecar token" />
      <button id="sc-connect" type="button">Ping Sidecar</button>
      <span id="sc-status" class="pill">disconnected</span>
    </div>
  </header>
  <main>
    <section>
      <h2>Captured Layout Shell</h2>
      <div id="layout-stage" class="stage"></div>
      <pre id="dom-tree"></pre>
    </section>
    <section>
      <h2>Endpoints &amp; Sidecar Relay</h2>
      <div id="endpoint-list" class="list"></div>
      <div class="bar">
        <select id="relay-method"><option>GET</option><option>POST</option><option>PUT</option></select>
        <input id="relay-url" type="text" placeholder="https://..." />
        <button id="relay-send" type="button">Relay</button>
      </div>
      <pre id="relay-out">Select an endpoint or enter a URL, enter your Sidecar token above, and click Relay.</pre>
    </section>
    <section>
      <h2>Fusion Bus &amp; Time-Machine State</h2>
      <div class="bar">
        <input id="bus-topic" type="text" value="fusion.*" placeholder="topic" />
        <input id="bus-msg" type="text" placeholder="event payload or JSON" />
        <button id="bus-emit" type="button">Emit Bus</button>
      </div>
      <div class="bar">
        <button id="state-save" class="ghost" type="button">Save Shell State</button>
        <button id="state-load" class="ghost" type="button">Restore Latest</button>
        <span id="state-rev" class="pill">no snapshot</span>
      </div>
      <pre id="bus-log">Waiting for Sidecar connection...</pre>
    </section>
    <section>
      <h2>Runtime Bridges &amp; Bundlers</h2>
      <pre id="runtime-info"></pre>
    </section>
  </main>
  <script id="voodoo-blueprint" type="application/json">%s</script>
  <script src="./app.js"></script>
</body>
</html>
`, escTitle, bp.Palette.BG, bp.Palette.Surface, bp.Palette.FG, bp.Palette.Muted, bp.Palette.Accent, bp.Palette.Border, bp.Palette.Font, escTitle, safeJSON)
}

const cloneProbeJS = `(() => {
  function pickColor(el, prop) {
    if (!el) return "";
    try {
      const c = getComputedStyle(el)[prop];
      if (!c || c === "transparent" || c === "rgba(0, 0, 0, 0)") return "";
      return c;
    } catch (_) { return ""; }
  }
  const body = document.body || document.documentElement;
  const bg = pickColor(body, "backgroundColor") || pickColor(document.documentElement, "backgroundColor");
  const fgEl = document.querySelector("h1, h2, p, button, [role='button']") || document.querySelector("#app-mount, #root, main") || body;
  const fg = pickColor(fgEl, "color") || pickColor(body, "color") || pickColor(document.documentElement, "color");
  let font = "";
  try { font = getComputedStyle(body).fontFamily || ""; } catch (_) {}
  const btn = document.querySelector("button, a[href], [role='button']");
  const nav = document.querySelector("nav, aside, header, main, [role='navigation'], [role='main'], form");
  const surface = pickColor(nav, "backgroundColor");
  const accent = pickColor(btn, "backgroundColor") || pickColor(document.querySelector("a[href]"), "color");
  const border = pickColor(nav || body, "borderColor") || pickColor(nav || body, "borderBottomColor");
  const muted = pickColor(document.querySelector("small, [aria-label], span"), "color");

  const vw = window.innerWidth || 1280;
  const vh = window.innerHeight || 720;
  const mount = document.querySelector("#app-mount, #root, #app, main") || body;
  const candidates = [];
  document.querySelectorAll("header, nav, aside, main, section, form").forEach(function (el) { candidates.push(el); });
  if (mount && mount.children) {
    for (let i = 0; i < mount.children.length; i++) {
      const ch = mount.children[i];
      candidates.push(ch);
      if (ch.children && ch.children.length <= 6) {
        for (let j = 0; j < ch.children.length; j++) candidates.push(ch.children[j]);
      }
    }
  }
  const seen = new Set();
  const regions = [];
  for (let i = 0; i < candidates.length && regions.length < 10; i++) {
    const el = candidates[i];
    if (!el || seen.has(el) || (el.hasAttribute && el.hasAttribute("data-voodoo"))) continue;
    seen.add(el);
    const r = el.getBoundingClientRect();
    if (r.width < 24 || r.height < 16) continue;
    const tag = el.tagName.toLowerCase();
    const role = (el.getAttribute && el.getAttribute("role")) || "";
    const cls = el.classList && el.classList.length > 0 ? String(el.classList[0]).replace(/[_-][A-Za-z0-9]{4,10}$/, "") : "";
    let label = tag;
    if (el.id) label += "#" + el.id;
    else if (role) label += "[" + role + "]";
    else if (cls) label += "." + cls;
    regions.push({
      id: el.id || "",
      tag: tag,
      role: role,
      label: label,
      x: Math.round(r.left),
      y: Math.round(r.top),
      w: Math.round(r.width),
      h: Math.round(r.height),
      xPct: Math.round((r.left / vw) * 1000) / 10,
      yPct: Math.round((r.top / vh) * 1000) / 10,
      wPct: Math.round((r.width / vw) * 1000) / 10,
      hPct: Math.round((r.height / vh) * 1000) / 10
    });
  }

  const resSet = new Set();
  try {
    const entries = performance.getEntriesByType("resource") || [];
    for (let i = 0; i < entries.length && resSet.size < 60; i++) {
      const e = entries[i];
      if (!e || (e.initiatorType !== "fetch" && e.initiatorType !== "xmlhttprequest")) continue;
      if (e.name) resSet.add(String(e.name));
    }
  } catch (_) {}

  return {
    viewport: [vw, vh],
    palette: { bg: bg, surface: surface, fg: fg, muted: muted, accent: accent, border: border, font: font },
    regions: regions,
    resources: Array.from(resSet)
  };
})()`

const cloneAppJS = `(async function () {
  function el(tag, cls, text) {
    const node = document.createElement(tag);
    if (cls) node.className = cls;
    if (text !== undefined) node.textContent = String(text);
    return node;
  }

  async function loadBlueprint() {
    if (location.protocol !== "file:") {
      try {
        const resp = await fetch("./blueprint.json");
        if (resp.ok) return await resp.json();
      } catch (_) {}
    }
    const inline = document.getElementById("voodoo-blueprint");
    return inline ? JSON.parse(inline.textContent || "{}") : {};
  }

  const bp = await loadBlueprint();
  const appId = bp.appId || "clone";
  const urlInput = document.getElementById("sc-url");
  const tokInput = document.getElementById("sc-token");
  const statusPill = document.getElementById("sc-status");
  const busLog = document.getElementById("bus-log");
  const stateRev = document.getElementById("state-rev");

  document.getElementById("app-title").textContent = (bp.name || appId) + " (clone)";
  document.getElementById("app-meta").textContent = (bp.viewport ? bp.viewport.join("x") : "") + " · " + (bp.endpoints ? bp.endpoints.length : 0) + " endpoints";

  urlInput.value = sessionStorage.getItem("voodoo.sidecar.url") || bp.sidecarUrl || "http://127.0.0.1:17890";
  sessionStorage.removeItem("voodoo.sidecar.token");
  tokInput.value = "";

  const stage = document.getElementById("layout-stage");
  for (const r of (bp.regions || [])) {
    const box = el("div", "region", r.label + " (" + r.w + "x" + r.h + ")");
    box.style.left = Math.max(0, Math.min(95, r.xPct)) + "%";
    box.style.top = Math.max(0, Math.min(95, r.yPct)) + "%";
    box.style.width = Math.max(4, Math.min(100, r.wPct)) + "%";
    box.style.height = Math.max(4, Math.min(100, r.hPct)) + "%";
    stage.appendChild(box);
  }

  function renderDom(node, depth, lines) {
    if (!node || lines.length >= 80) return;
    let line = "  ".repeat(depth) + "<" + node.tag + (node.id ? "#" + node.id : "");
    if (Array.isArray(node.classes) && node.classes.length) line += "." + node.classes.join(".");
    line += ">";
    if (node.rect) line += " [" + node.rect + "]";
    lines.push(line);
    if (Array.isArray(node.children)) {
      for (const ch of node.children) renderDom(ch, depth + 1, lines);
    }
  }
  const domLines = [];
  renderDom(bp.dom, 0, domLines);
  document.getElementById("dom-tree").textContent = domLines.join("\n") || "(no DOM nodes captured)";

  const rtLines = [];
  if (bp.runtime) {
    for (const br of (bp.runtime.bridges || [])) rtLines.push("bridge: " + br.name + " -> " + (br.keys || []).slice(0, 8).join(", "));
    for (const m of (bp.runtime.bundlers || [])) rtLines.push("bundler: " + m.kind + (m.global ? " (" + m.global + ")" : "") + (m.root ? " root=" + m.root : ""));
    if (Array.isArray(bp.webSockets) && bp.webSockets.length) rtLines.push("websockets: " + bp.webSockets.join(", "));
  }
  document.getElementById("runtime-info").textContent = rtLines.join("\n") || "(no preload bridges or bundlers detected)";

  const epList = document.getElementById("endpoint-list");
  const relayMethod = document.getElementById("relay-method");
  const relayUrl = document.getElementById("relay-url");
  for (const ep of (bp.endpoints || [])) {
    const row = el("div", "row");
    const badge = el("span", "pill", ep.method + (ep.status ? " " + ep.status : ""));
    const urlSpan = el("span", "url", ep.url);
    const pick = el("button", "ghost", "Use");
    pick.type = "button";
    pick.addEventListener("click", function () {
      relayMethod.value = ep.method === "POST" || ep.method === "PUT" ? ep.method : "GET";
      relayUrl.value = ep.url;
    });
    row.appendChild(badge);
    row.appendChild(urlSpan);
    row.appendChild(pick);
    epList.appendChild(row);
  }
  if ((bp.endpoints || []).length > 0) relayUrl.value = bp.endpoints[0].url;

  function scCfg() {
    const u = urlInput.value.trim().replace(/\/+$/, "");
    const t = tokInput.value.trim();
    const local = /^http:\/\/127\.0\.0\.1:([1-9][0-9]{0,4})$/.exec(u);
    if (!local || Number(local[1]) > 65535) {
      statusPill.textContent = "Use the http://127.0.0.1:port from Sidecar status";
      return { url: "", token: "" };
    }
    sessionStorage.setItem("voodoo.sidecar.url", u);
    return { url: u, token: t };
  }

  const localFetch = (url, options) => fetch(url, { ...options, credentials: "omit", redirect: "error", referrerPolicy: "no-referrer" });

  let busWS = null;
  function connectBus() {
    const cfg = scCfg();
    if (!cfg.url || !cfg.token) return;
    if (busWS) { try { busWS.close(); } catch (_) {} }
    const wsURL = cfg.url.replace(/^http/i, "ws") + "/ws/bus?app=" + encodeURIComponent("clone-" + appId);
    busWS = new WebSocket(wsURL, ["voodoo.v1", "token." + cfg.token]);
    busWS.addEventListener("open", function () {
      const topic = document.getElementById("bus-topic").value.trim() || "*";
      busWS.send(JSON.stringify({ type: "subscribe", topic: topic }));
      busLog.textContent = "Subscribed to bus topic: " + topic + "\n";
    });
    busWS.addEventListener("message", function (ev) {
      busLog.textContent = "[" + new Date().toLocaleTimeString() + "] " + ev.data + "\n" + busLog.textContent.slice(0, 4000);
    });
  }

  async function pingSidecar() {
    const cfg = scCfg();
    if (!cfg.token) {
      if (cfg.url) statusPill.textContent = "token required";
      return;
    }
    try {
      const resp = await localFetch(cfg.url + "/api/status", { headers: { "X-Voodoo-Token": cfg.token } });
      const data = await resp.json();
      if (!resp.ok) throw new Error(data.error || ("http " + resp.status));
      statusPill.textContent = "connected (rooms:" + data.rooms + " bus:" + data.busPeers + ")";
      connectBus();
    } catch (err) {
      statusPill.textContent = "error: " + (err && err.message ? err.message : err);
    }
  }

  document.getElementById("sc-connect").addEventListener("click", pingSidecar);

  document.getElementById("relay-send").addEventListener("click", async function () {
    const cfg = scCfg();
    const out = document.getElementById("relay-out");
    if (!cfg.token) { out.textContent = "Enter Sidecar token in top bar first."; return; }
    out.textContent = "Relaying via sidecar...";
    try {
      const resp = await localFetch(cfg.url + "/api/relay", {
        method: "POST",
        headers: { "X-Voodoo-Token": cfg.token, "Content-Type": "application/json" },
        body: JSON.stringify({ method: relayMethod.value, url: relayUrl.value.trim() })
      });
      const data = await resp.json();
      out.textContent = JSON.stringify(data, null, 2);
    } catch (err) {
      out.textContent = "Relay failed: " + String(err);
    }
  });

  document.getElementById("bus-emit").addEventListener("click", function () {
    if (!busWS || busWS.readyState !== 1) { connectBus(); return; }
    const topic = document.getElementById("bus-topic").value.trim() || "fusion.clone";
    const raw = document.getElementById("bus-msg").value.trim();
    let payload = raw;
    try { payload = JSON.parse(raw); } catch (_) {}
    busWS.send(JSON.stringify({ type: "publish", topic: topic, data: payload || { from: appId } }));
  });

  document.getElementById("state-save").addEventListener("click", async function () {
    const cfg = scCfg();
    if (!cfg.token) return;
    const resp = await localFetch(cfg.url + "/api/state/" + encodeURIComponent(appId) + "/clone-shell", {
      method: "PUT",
      headers: { "X-Voodoo-Token": cfg.token, "Content-Type": "application/json" },
      body: JSON.stringify({ data: { relayUrl: relayUrl.value, savedAt: new Date().toISOString() } })
    });
    const rec = await resp.json();
    stateRev.textContent = rec.rev || ("http " + resp.status);
  });

  document.getElementById("state-load").addEventListener("click", async function () {
    const cfg = scCfg();
    if (!cfg.token) return;
    const resp = await localFetch(cfg.url + "/api/state/" + encodeURIComponent(appId) + "/clone-shell", {
      headers: { "X-Voodoo-Token": cfg.token }
    });
    if (!resp.ok) { stateRev.textContent = "none"; return; }
    const snap = await resp.json();
    stateRev.textContent = snap.rev || "loaded";
    if (snap.data && snap.data.relayUrl) relayUrl.value = snap.data.relayUrl;
  });

  if (tokInput.value) pingSidecar();
})();
`
