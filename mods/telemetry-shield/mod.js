const RULES = [
  { tag: "science", re: /\/api\/v\d+\/(science|track)\b/i },
  { tag: "error-proxy", re: /\/error-reporting-proxy\b/i }
];

let blockedCount = 0;
let paused = false;
let expanded = false;
const logs = [];

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = String(text);
  return n;
}

function matchRule(rawUrl) {
  let url;
  try { url = new URL(rawUrl, location.href); } catch { return ""; }
  if (url.protocol === "sentry-ipc:") return "sentry-ipc";
  if (url.protocol !== "http:" && url.protocol !== "https:") return "";
  if (/(^|\.)sentry\.io$/i.test(url.hostname)) return "sentry";
  for (const rule of RULES) if (rule.re.test(url.pathname)) return rule.tag;
  return "";
}

voodoo.style(`
  .vs-root { position: fixed; top: 40px; right: 16px; z-index: 2147483646; font: 12px/1.35 system-ui, sans-serif; color: #ecfdf5; }
  .vs-pill { cursor: pointer; display: inline-flex; align-items: center; gap: 7px; padding: 6px 11px; border-radius: 999px; background: rgba(12,24,20,.93); border: 1px solid rgba(52,211,153,.55); box-shadow: 0 8px 24px rgba(0,0,0,.45); }
  .vs-pill.paused { background: rgba(34,24,14,.93); border-color: rgba(251,191,36,.6); color: #fef3c7; }
  .vs-dot { width: 8px; height: 8px; border-radius: 50%; background: #34d399; }
  .vs-pill.paused .vs-dot { background: #fbbf24; }
  .vs-panel { display: none; margin-top: 7px; width: 320px; background: rgba(13,17,23,.96); border: 1px solid rgba(255,255,255,.14); border-radius: 11px; padding: 10px; box-shadow: 0 12px 32px rgba(0,0,0,.55); }
  .vs-panel.open { display: flex; flex-direction: column; gap: 8px; }
  .vs-bar { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
  .vs-btn { cursor: pointer; background: rgba(52,211,153,.18); color: #ecfdf5; border: 1px solid rgba(52,211,153,.45); border-radius: 7px; padding: 3px 8px; font-size: 11px; font-weight: 600; }
  .vs-list { display: flex; flex-direction: column; gap: 4px; max-height: 150px; overflow: auto; }
  .vs-item { font-family: ui-monospace, monospace; font-size: 10px; padding: 4px 6px; border-radius: 6px; background: rgba(255,255,255,.05); word-break: break-all; }
`);

const root = voodoo.mount(el("div", "vs-root"));
root.setAttribute("data-voodoo-mod", "telemetry-shield");
root.setAttribute("data-blocked-count", "0");
root.setAttribute("data-paused", "false");

const pill = el("div", "vs-pill");
const dot = el("span", "vs-dot");
const label = el("span", "", "Shield · 0 blocked");
pill.appendChild(dot);
pill.appendChild(label);

const panel = el("div", "vs-panel");
const bar = el("div", "vs-bar");
const toggleBtn = el("button", "vs-btn", "Pause");
toggleBtn.type = "button";
const clearBtn = el("button", "vs-btn", "Clear Log");
clearBtn.type = "button";
bar.appendChild(toggleBtn);
bar.appendChild(clearBtn);

const list = el("div", "vs-list");
panel.appendChild(bar);
panel.appendChild(list);
root.appendChild(pill);
root.appendChild(panel);

function render() {
  if (voodoo.signal.aborted) return;
  if (!root.isConnected) document.body?.append(root);
  root.setAttribute("data-blocked-count", String(blockedCount));
  root.setAttribute("data-paused", paused ? "true" : "false");
  pill.classList.toggle("paused", paused);
  label.textContent = (paused ? "Shield (Paused) · " : "Shield · ") + blockedCount + " blocked";
  toggleBtn.textContent = paused ? "Resume" : "Pause";
  const rows = [];
  for (const entry of logs) {
    rows.push(el("div", "vs-item", entry.time + " [" + entry.tag + "] " + entry.method + " " + entry.url));
  }
  if (rows.length === 0) rows.push(el("div", "vs-item", "No telemetry probes intercepted yet."));
  list.replaceChildren.apply(list, rows);
}

function recordBlocked(method, url, tag) {
  blockedCount++;
  // Never put userinfo, application paths, query strings or fragments in the HUD.
  let short = "";
  try { short = new URL(url, location.href).origin.slice(0,96); } catch {}
  logs.unshift({ time: new Date().toLocaleTimeString(), method: method || "POST", tag: tag, url: short });
  if (logs.length > 25) logs.length = 25;
  render();
}

voodoo.onCleanup(voodoo.net.interceptFetch(
  function (url) { return matchRule(url) !== ""; },
  function (ctx) {
    if (paused) return ctx.proceed();
    recordBlocked(ctx.method, ctx.url, matchRule(ctx.url));
    return ctx.respond(null, { status: 204, statusText: "No Content" });
  }
));

if (typeof navigator !== "undefined" && typeof navigator.sendBeacon === "function") {
  voodoo.patch(navigator, "sendBeacon", function (orig) {
    return function (url, data) {
      const tag = matchRule(url);
      if (!voodoo.signal.aborted && !paused && tag) {
        recordBlocked("BEACON", url, tag);
        return true;
      }
      return orig.call(navigator, url, data);
    };
  });
}

if (typeof XMLHttpRequest !== "undefined" && XMLHttpRequest.prototype) {
  const probes = new WeakMap(), completed = new Set();
  const fields = [["readyState", () => 4], ["status", () => 204]];
  function release(xhr) {
    const probe = probes.get(xhr);
    probes.delete(xhr);
    if (!probe?.ref) return;
    completed.delete(probe.ref);
    for (const [key,get] of fields) {
      if (Object.getOwnPropertyDescriptor(xhr,key)?.get === get) delete xhr[key];
    }
  }
  voodoo.onCleanup(() => {
    for (const ref of completed) {
      const xhr = ref.deref();
      if (xhr) release(xhr);
    }
    completed.clear();
  });
  voodoo.patch(XMLHttpRequest.prototype, "open", orig => function(method, url) {
    release(this);
    const result = orig.apply(this, arguments);
    const tag = matchRule(url);
    if (tag) probes.set(this, {method:String(method).toUpperCase(), url:new URL(url,location.href).origin, tag});
    return result;
  });
  voodoo.patch(XMLHttpRequest.prototype, "abort", orig => function() {
    release(this);
    return orig.apply(this, arguments);
  });
  voodoo.patch(XMLHttpRequest.prototype, "send", orig => function() {
    const probe = probes.get(this);
    if (voodoo.signal.aborted || paused || !probe) return orig.apply(this, arguments);
    if (probe.sent) return;
    probe.sent = true;
    recordBlocked("XHR " + probe.method, probe.url, probe.tag);
    const current = () => !voodoo.signal.aborted && probes.get(this) === probe;
    Promise.resolve().then(() => {
      if (!current()) return;
      // Keep the completion visible until reopen or teardown without retaining
      // requests (which can contain large responses) for the lifetime of a tab.
      if (completed.size % 64 === 0) for (const ref of completed) if (!ref.deref()) completed.delete(ref);
      probe.ref = new WeakRef(this);
      completed.add(probe.ref);
      try {
        for (const [key,get] of fields) {
          if (!Object.hasOwn(this,key)) Object.defineProperty(this,key,{get,configurable:true});
        }
        for (const name of ["readystatechange","load","loadend"]) {
          if (current()) this.dispatchEvent(new Event(name));
        }
      } catch { release(this); }
    });
  });
}

voodoo.listen(pill,"click", () => { expanded = !expanded; panel.classList.toggle("open", expanded); });
voodoo.listen(toggleBtn,"click", () => { paused = !paused; render(); });
voodoo.listen(clearBtn,"click", () => { logs.length = 0; render(); });
voodoo.listen(window,"popstate",render);
voodoo.listen(window,"pageshow",render);
render();
