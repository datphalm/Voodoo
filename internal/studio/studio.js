import {createLabs} from "./labs.js";
import {createDrivers} from "./drivers.js";

const get = id => document.getElementById(id);
const make = (tag, cls, text) => {
  const node = document.createElement(tag);
  if (cls) node.className = cls;
  if (text != null) node.textContent = text;
  return node;
};
function svg(tag, attrs) {
  const node = document.createElementNS("http://www.w3.org/2000/svg", tag);
  for (const [key, value] of Object.entries(attrs)) node.setAttribute(key, value);
  return node;
}
function icon(name) {
  const node = svg("svg", {"aria-hidden": true});
  node.append(svg("use", {href: "#" + name}));
  return node;
}
function button(name, click, glyph) {
  const node = make("button");
  node.type = "button";
  node.addEventListener("click", click);
  if (glyph) node.append(icon(glyph));
  node.append(name);
  return node;
}
function empty(title, hint) {
  const wrap = make("div", "empty");
  wrap.append(make("strong", "", title), make("span", "", hint));
  return wrap;
}
function titleLine(name, detail) {
  const line = make("div", "grow");
  line.append(make("strong", "cut", name), make("small", "mono cut", detail));
  return line;
}

let token = "", target = "", panel = "activity", targets = [], loading = 0;
let socket, retry, reconnectDelay = 500, sequence = 0, refreshGraph, connected = false;
const frames = [], logs = {};
const scope = get("scope");
const navigation = document.querySelectorAll("nav button");
function notice(text = "", error = false) {
  get("feedback").textContent = text;
  get("feedback").classList.toggle("error", error);
}
function report(err) {
  notice(err.message || "Request failed", true);
}
async function api(path, body) {
  const headers = {Authorization: "Bearer " + token};
  if (body && !(body instanceof Uint8Array)) {
    headers["Content-Type"] = "application/json";
    body = JSON.stringify(body);
  }
  const response = await fetch("/api/" + path, {
    method: body ? "POST" : "GET", headers, body,
    credentials: "omit", redirect: "error", signal: AbortSignal.timeout(20000)
  });
  if (!response.ok) {
    if (response.status === 401) {
      if (!get("studio").hidden) disconnect();
      throw new Error("Invalid or expired session token.");
    }
    throw new Error((await response.text()).trim() || "Studio request failed.");
  }
  return response.status === 204 ? null : response.json();
}
function disconnect() {
  token = "";
  clearTimeout(retry);
  socket?.close();
  get("studio").hidden = true;
  location.reload();
}
get("disconnect").onclick = get("logout").onclick = disconnect;
window.addEventListener("pagehide", () => {
  token = "";
  clearTimeout(retry);
  socket?.close();
});
window.addEventListener("pageshow", e => { if (e.persisted) location.reload(); });

get("login").onsubmit = async e => {
  e.preventDefault();
  const submit = e.currentTarget.querySelector("button");
  submit.disabled = true;
  get("login-error").textContent = "";
  token = get("token").value.trim();
  get("token").value = "";
  try {
    setTargets(await api("targets") || []);
    // A fresh installation can have zero providers. In that case setTargets
    // has no selection change to trigger the initial render.
    if (!target) await loadPanel();
    get("gate").hidden = true;
    get("studio").hidden = false;
    get("address").textContent = location.host;
    connect();
    setInterval(() => {
      if (!document.hidden && !refreshing) refresh(false);
    }, 10000);
    setInterval(drawTraffic, 1000);
    drawTraffic();
    navigation[0].focus();
  } catch (err) {
    token = "";
    get("login-error").textContent = err.message;
    get("token").focus();
  } finally {
    submit.disabled = false;
  }
};
function setTargets(list) {
  const previous = target;
  targets = list;
  if (!list.some(t => t.id === target)) target = list[0]?.id || "";
  scope.replaceChildren();
  scope.disabled = !list.length;
  if (!list.length) scope.add(new Option("No connected targets", ""));
  for (const t of list) scope.add(new Option(t.name || t.id, t.id));
  scope.value = target;
  get("target-count").textContent = list.length;
  const container = get("targets");
  container.replaceChildren();
  if (!list.length) container.append(empty("No connected targets", "Run voodoo scan or voodoo vdp connect --help, connect a target, then choose Refresh."));
  for (const t of list) {
    const row = button("", () => selectTarget(t.id));
    row.className = t.id === target ? "item selected" : "item";
    row.setAttribute("aria-pressed", t.id === target);
    row.append(icon("target"), t.drivers?.length ? titleLine(t.name || t.id, t.drivers.join(" · ")) : make("strong", "grow cut", t.name || t.id));
    if (t.isolated) row.append(make("span", "tag", "isolated"));
    if (t.pid) row.append(make("span", "mono", "PID " + t.pid));
    row.append(make("span", "tag", t.kind), icon("right"));
    container.append(row);
  }
  if (previous !== target) resetScope();
}
function resetScope() {
  clearTimeout(refreshGraph);
  refreshGraph = null;
  if (get("confirm").open) get("confirm").close("cancel");
  // A frame and an inspector result belong to the target that supplied them.
  // Preserve pasted input and local files, clear captured bytes on a switch.
  if (captured) resetBytes();
  notice();
  selectedNode = "";
  visibleLimit = 300;
  get("node-filter").value = "";
  collapsed.clear();
  framesMenu();
  loadPanel();
}
function selectTarget(id) {
  if (target === id || !targets.some(t => t.id === id)) return;
  target = id;
  setTargets(targets);
  resetScope();
}
scope.onchange = () => selectTarget(scope.value);

let refreshing = false;
async function refresh(force) {
  if (refreshing) return;
  refreshing = true;
  get("reload").disabled = true;
  try {
    const before = target;
    const latest = await api("targets") || [];
    if (force || JSON.stringify(targets) !== JSON.stringify(latest)) setTargets(latest);
    if (force && before === target) {
      notice();
      await loadPanel();
    }
  } catch (err) {
    report(err);
  } finally {
    refreshing = false;
    get("reload").disabled = false;
  }
}
get("reload").onclick = () => refresh(true);
function revealPanel() {
  const current = document.querySelector("nav [aria-current=page]");
  const nav = current.parentElement;
  if (nav.scrollWidth <= nav.clientWidth) return;
  const button = current.getBoundingClientRect(), bounds = nav.getBoundingClientRect();
  if (button.left < bounds.left || button.right > bounds.right) {
    nav.scrollLeft += button.left - bounds.left + (button.width - bounds.width) / 2;
  }
}
window.addEventListener("resize", revealPanel);
for (const item of navigation) {
  item.onkeydown = e => {
    if (e.altKey || e.ctrlKey || e.metaKey || e.shiftKey || e.isComposing) return;
    const index = Array.prototype.indexOf.call(navigation, item);
    const n = navigation.length;
    let next;
    switch (e.key) {
      case "ArrowRight": case "ArrowDown": next = (index + 1) % n; break;
      case "ArrowLeft": case "ArrowUp": next = (index + n - 1) % n; break;
      case "Home": next = 0; break;
      case "End": next = n - 1; break;
      default: return;
    }
    e.preventDefault();
    navigation[next].focus();
    navigation[next].click();
  };
  item.onclick = () => {
    for (const other of navigation) other.removeAttribute("aria-current");
    item.setAttribute("aria-current", "page");
    revealPanel();
    get("panel-" + panel).hidden = true;
    panel = item.dataset.panel;
    get("heading").textContent = item.textContent;
    get("panel-" + panel).hidden = false;
    notice();
    loadPanel();
  };
}
async function loadPanel() {
  const version = ++loading;
  const driverView = drivers.activate(panel);
  if (labs.activate(panel)) return;
  if (driverView) return;
  if (panel === "activity" || panel === "mcp") {
    drawLog(panel === "activity" ? "bus" : "mcp");
    drawTraffic();
    return;
  }
  if (panel === "wire") { framesMenu(); return; }
  const render = {graph: showNodes, branches: showBranches, mods: showMods}[panel];
  const section = get("panel-" + panel);
  if (!target) {
    section.inert = false;
    section.removeAttribute("aria-busy");
    render([]);
    notice("Connect a target, then choose Refresh.");
    return;
  }
  section.setAttribute("aria-busy", "true");
  section.inert = true;
  try {
    const data = await api(panel + "?target=" + encodeURIComponent(target));
    if (version === loading) render(data || []);
  } catch (err) {
    if (version === loading) {
      render([]);
      report(err);
    }
  } finally {
    if (version === loading) {
      section.inert = false;
      section.removeAttribute("aria-busy");
    }
  }
}

function connection(text, live) {
  get("status").textContent = text;
  get("status").classList.toggle("live", live);
}
function reconnect() {
  if (!token) return;
  connection("Reconnecting", false);
  clearTimeout(retry);
  retry = setTimeout(connect, reconnectDelay);
  reconnectDelay = Math.min(15000, reconnectDelay * 2);
}
async function connect() {
  try {
    const {ticket} = await api("ticket", {});
    if (!token) return;
    socket = new WebSocket("ws://" + location.host + "/ws/events", ["voodoo.events", "ticket." + ticket]);
    socket.onopen = () => {
      connection("Live", true);
      reconnectDelay = 500;
      if (connected) refresh(true);
      connected = true;
    };
    socket.onclose = reconnect;
    socket.onmessage = ({data}) => {
      const event = JSON.parse(data);
      if (event.sequence <= sequence) return;
      if (sequence && event.sequence > sequence + 1) {
        notice("Some events expired while disconnected. The latest available history is shown.", true);
      }
      sequence = event.sequence;
      if (event.kind === "studio") {
        if (event.target === target) labs.changed(event.name);
        return;
      }
      if (event.kind === "wire") {
        frames.unshift(event);
        if (frames.length > 24) frames.pop();
        if (panel === "wire" && document.activeElement !== get("frames")) framesMenu();
        return;
      }
      const log = logs[event.kind];
      if (!log) return;
      if (event.kind === "bus") {
        countEvent(event.at);
        if (panel === "graph" && event.name === "graph.changed" && (!event.target || event.target === target) && !refreshGraph) {
          refreshGraph = setTimeout(() => {
            refreshGraph = null;
            if (!document.hidden && panel === "graph" && !get("panel-graph").inert) loadPanel();
          }, 800);
        }
      }
      log.rows.unshift(event);
      if (log.rows.length > 200) log.rows.pop();
      drivers.changed(event);
      if (!log.paused && !log.timer && !document.hidden && panel === log.panel) {
        log.timer = setTimeout(() => {
          log.timer = 0;
          if (!log.paused && panel === log.panel) drawLog(event.kind);
        }, 120);
      }
    };
  } catch {
    reconnect();
  }
}
document.addEventListener("visibilitychange", () => {
  if (!document.hidden && (panel === "activity" || panel === "mcp")) {
    drawLog(panel === "activity" ? "bus" : "mcp");
    drawTraffic();
  }
});

const buckets = new Map();
function countEvent(at) {
  const second = Math.floor(Date.parse(at) / 1000);
  const now = Math.floor(Date.now() / 1000);
  if (second >= now - 60 && second <= now) buckets.set(second, (buckets.get(second) || 0) + 1);
}
function drawTraffic() {
  const now = Math.floor(Date.now() / 1000);
  for (const key of buckets.keys()) if (key < now - 60) buckets.delete(key);
  if (panel !== "activity" || document.hidden) return;
  get("rate").textContent = buckets.get(now - 1) || 0;
  const peak = Math.max(1, ...buckets.values());
  const bars = [];
  for (let i = 0; i < 60; i++) {
    const count = buckets.get(now - 60 + i) || 0;
    const height = count ? Math.max(3, 56 * count / peak) : 2;
    const bar = svg("rect", {x: i * 6, y: 58 - height, width: 4, height, rx: 1});
    if (!count) bar.classList.add("zero");
    bars.push(bar);
  }
  get("chart").replaceChildren(...bars);
}

function initLog(kind, title, columns) {
  const log = logs[kind] = {
    panel: kind === "bus" ? "activity" : "mcp", rows: [], body: make("div", "log scroll"),
    count: make("span", "count", 0), filter: make("input"), cache: new WeakMap()
  };
  const bar = make("div", "bar");
  const filter = make("label", "filter");
  log.filter.type = "search";
  log.filter.placeholder = "Filter " + (kind === "bus" ? "events" : "tools");
  log.filter.setAttribute("aria-label", log.filter.placeholder);
  log.filter.oninput = () => drawLog(kind);
  filter.append(icon("search"), log.filter);
  const pause = button("Pause", () => {
    log.paused = log.paused ? null : log.rows.slice();
    pause.replaceChildren(icon(log.paused ? "play" : "pause"), log.paused ? "Resume" : "Pause");
    drawLog(kind);
  }, "pause");
  const clear = button("", () => {
    log.rows = [];
    if (log.paused) log.paused = [];
    drawLog(kind);
  }, "clear");
  clear.title = "Clear local view";
  clear.setAttribute("aria-label", clear.title);
  bar.append(make("h2", "", title), log.count, filter, pause, clear);
  log.head = make("div", "row log-head");
  for (const column of columns) log.head.append(make("span", "", column));
  log.body.append(log.head);
  get(kind + "-log").append(bar, log.body);
}
function asText(value, indent) {
  try { return JSON.stringify(value, null, indent); }
  catch { return "Payload exceeds the browser display limit."; }
}
function drawLog(kind) {
  const log = logs[kind];
  const term = log.filter.value.toLowerCase().trim();
  const rows = log.paused || log.rows;
  const matches = term ? rows.filter(e => [e.target, e.name, e.status, asText(e.data)].join(" ").toLowerCase().includes(term)) : rows;
  log.count.textContent = matches.length;
  const elements = [];
  if (!matches.length) {
    elements.push(term ? empty("No matching entries", "Try another filter.") :
      kind === "bus" ? empty("Waiting for bus events", "Published topics from connected targets appear here.") :
      empty("Waiting for tool calls", "Run a voodoo MCP tool to see its status and duration."));
  }
  for (const event of matches) {
    if (log.cache.has(event)) {
      elements.push(log.cache.get(event));
      continue;
    }
    const row = make("details");
    log.cache.set(event, row);
    const summary = make("summary", "row");
    const date = new Date(event.at);
    const clock = date.toTimeString().slice(0, 8) + "." + String(date.getMilliseconds()).padStart(3, "0");
    summary.append(make("time", "", clock), make("span", "cut", event.target || "host"), make("code", "cut", event.name));
    if (kind === "mcp") {
      const tone = /^(ok|success|completed)$/i.test(event.status) ? "good" : /fail|error/i.test(event.status) ? "bad" : "";
      summary.append(make("span", "tag cut " + tone, event.status || "received"), make("span", "mono", (event.durationMs || 0).toFixed(1) + " ms"));
    } else {
      summary.append(make("span", "mono cut", (asText(event.data) || "—").slice(0, 300)));
    }
    const details = make("pre");
    row.ontoggle = () => { if (row.open && !details.textContent) details.textContent = asText(event, 2); };
    row.append(summary, details);
    elements.push(row);
  }
  // Reuse expanded rows and keep keyboard focus during a live burst.
  const pinned = log.body.scrollTop === 0;
  let anchor = log.head.nextElementSibling;
  for (const row of elements) {
    if (row === anchor) anchor = anchor.nextElementSibling;
    else log.body.insertBefore(row, anchor);
  }
  while (anchor) {
    const next = anchor.nextElementSibling;
    anchor.remove();
    anchor = next;
  }
  if (pinned) log.body.scrollTop = 0;
}
initLog("bus", "voodoo.bus", ["Time", "Target", "Topic", "Payload"]);
initLog("mcp", "Tool calls", ["Time", "Target", "Tool", "Status", "Duration"]);

let nodes = [], selectedNode = "", visibleLimit = 300, lastSnapshot = "";
const collapsed = new Set();
function showNodes(list, selected = "", sameTree = false) {
  if (list) nodes = list;
  if (selected) {
    selectedNode = selected;
    get("node-filter").value = "";
    collapsed.clear();
  }
  if (!nodes.some(n => n.id === selectedNode)) selectedNode = nodes[0]?.id || "";
  if (!sameTree || selected) drawTree();
  drawNode();
}
get("node-filter").oninput = () => { visibleLimit = 300; drawTree(); };
function drawTree() {
  const filter = get("node-filter").value.trim().toLowerCase();
  const container = get("nodes");
  const children = new Map();
  const ids = new Set(nodes.map(n => n.id));
  for (const node of nodes) {
    const parent = ids.has(node.parent) ? node.parent : "";
    if (!children.has(parent)) children.set(parent, []);
    children.get(parent).push(node);
  }
  const seen = new Set(), visible = [];
  const walk = start => {
    const stack = [[start, 0, false]];
    while (stack.length) {
      const [node, depth, hidden] = stack.pop();
      if (seen.has(node.id)) continue;
      seen.add(node.id);
      if (!hidden) visible.push([node, depth]);
      const nested = children.get(node.id) || [];
      const hide = hidden || collapsed.has(node.id);
      for (let i = nested.length - 1; i >= 0; i--) stack.push([nested[i], depth + 1, hide]);
    }
  };
  if (filter) {
    for (const n of nodes) {
      if ([n.id, n.provider, n.kind, n.name, n.role].join(" ").toLowerCase().includes(filter)) visible.push([n, 0]);
    }
  } else {
    for (const root of children.get("") || []) walk(root);
    for (const n of nodes) if (!seen.has(n.id)) walk(n);
  }
  get("node-count").textContent = filter ? visible.length + " / " + nodes.length : nodes.length;
  const rows = [];
  if (!visible.length) rows.push(filter ? empty("No matches", "Try a different name, role or provider.") : empty("No nodes", "Refresh after connecting a graph provider."));
  for (const [node, depth] of visible.slice(0, visibleLimit)) {
    const line = make("div", "node" + (selectedNode === node.id ? " selected" : ""));
    for (let i = 0; i < Math.min(depth, 14); i++) line.append(make("span", "indent"));
    const toggle = button("", () => {
      if (collapsed.has(node.id)) collapsed.delete(node.id);
      else collapsed.add(node.id);
      drawTree();
    }, "right");
    toggle.className = "toggle";
    toggle.disabled = Boolean(filter) || !children.has(node.id);
    toggle.setAttribute("aria-label", "Show or hide child nodes");
    if (!toggle.disabled) toggle.setAttribute("aria-expanded", !collapsed.has(node.id));
    const pick = button("", () => {
      selectedNode = node.id;
      container.querySelector(".selected")?.classList.remove("selected");
      line.classList.add("selected");
      drawNode();
    });
    pick.className = "grow";
    pick.title = node.id;
    pick.append(make("span", "tag", node.role || node.kind), make("span", "cut", node.name || node.id), make("span", "mono", node.kind === "vdp" ? node.provider : node.kind));
    line.append(toggle, pick);
    rows.push(line);
  }
  if (visible.length > visibleLimit) rows.push(button("Show more nodes", () => { visibleLimit += 300; drawTree(); }));
  container.replaceChildren(...rows);
}
function drawNode() {
  const node = nodes.find(n => n.id === selectedNode);
  const info = get("node-info");
  get("copy-node").disabled = !node;
  if (!node) {
    lastSnapshot = "";
    info.replaceChildren(empty("No selection", "Select a node to inspect its properties."));
    return;
  }
  // Do not reset expanded details or keyboard focus on an unchanged poll.
  const snapshot = panel === "drivers" ? asText(node) : "";
  if (snapshot && lastSnapshot === snapshot) return;
  lastSnapshot = snapshot;
  const expanded = Array.from(info.querySelectorAll("details[open]"), row => row.firstChild.textContent);
  info.replaceChildren(make("h2", "", node.name || node.role), make("code", "", node.id));
  for (const [key, value] of [["Provider", node.provider], ["Kind", node.kind], ["Role", node.role], ["Revision", node.revision], ["Parent", node.parent]]) {
    if (value == null || value === "") continue;
    const row = make("div", "key-value");
    row.append(make("span", "", key), make("code", "", value));
    info.append(row);
  }
  if (panel === "drivers" && node.cells?.length) {
    info.append(make("h3", "", "State cells · revision"));
    for (const cell of node.cells) {
      const row = make("div", "key-value");
      const hidden = cell.value === "[redacted]";
      row.append(make("span", "", cell.name + " · " + cell.revision),
        make("code", hidden ? "redacted" : "", hidden ? "Redacted" : asText(cell.value)));
      info.append(row);
    }
  }
  for (const [key, value] of [["Attributes", node.attributes], ["State cells", panel === "drivers" ? null : node.cells], ["Actions", node.actions]]) {
    if (!value || !Object.keys(value).length) continue;
    info.append(make("h3", "", key), jsonTree(value));
  }
  if (panel === "drivers") {
    for (const row of info.querySelectorAll("details")) row.open = expanded.includes(row.firstChild.textContent);
  }
}
get("copy-node").onclick = async () => {
  try {
    await navigator.clipboard.writeText(selectedNode);
    notice("Node ID copied");
  } catch { notice("Clipboard unavailable", true); }
};

function jsonTree(value) {
  const root = make("div", "json");
  function populate(container, data) {
    const keys = Object.keys(data);
    let offset = 0;
    function more() {
      const end = Math.min(offset + 64, keys.length);
      for (; offset < end; offset++) {
        const key = keys[offset], val = data[key];
        const field = make("span", "field", key);
        if (val && typeof val === "object") {
          const row = make("details"), summary = make("summary"), nested = make("div", "nested");
          summary.append(field, make("span", "muted", "  " + (Array.isArray(val) ? "[" + val.length + "]" : "{" + Object.keys(val).length + "}")));
          row.ontoggle = () => { if (row.open && !nested.childElementCount) populate(nested, val); };
          row.append(summary, nested);
          container.append(row);
        } else {
          const row = make("div");
          row.append(field, "  ", make("span", "leaf", JSON.stringify(val)));
          container.append(row);
        }
      }
      if (offset < keys.length) container.append(button("Show more fields", e => { e.currentTarget.remove(); more(); }));
    }
    more();
  }
  if (value !== null && typeof value === "object" && Object.keys(value).length) populate(root, value);
  else root.textContent = JSON.stringify(value);
  return root;
}

const hex = get("hex"), format = get("format"), maxBytes = 10 << 20;
let binary, inspection = 0, captured = false;
function resetBytes() {
  inspection++;
  binary = null;
  captured = false;
  get("decoded").replaceChildren(empty("No decoded data", "Select a format, add bytes and choose Inspect."));
  get("dump").textContent = "";
  get("size").textContent = "";
  get("file-info").textContent = "Maximum file size 10 MiB";
  hex.placeholder = "Paste hexadecimal bytes or drop a file here";
}
resetBytes();
hex.oninput = resetBytes;
format.onchange = () => {
  inspection++;
  get("decoded").replaceChildren(empty("Format changed", "Inspect the input with the selected decoder."));
};
function useBytes(bytes, source, kind) {
  resetBytes();
  binary = bytes;
  if (kind) format.value = kind;
  hex.value = "";
  hex.placeholder = "Paste hexadecimal bytes to replace the loaded input";
  get("file-info").textContent = source + "  ·  " + bytes.length.toLocaleString() + " bytes";
  preview(bytes);
}
async function loadFile(file) {
  if (!file) return;
  hex.value = "";
  resetBytes();
  if (!file.size || file.size > maxBytes) return notice("Select a nonempty file up to 10 MiB.", true);
  const version = ++inspection;
  try {
    const bytes = new Uint8Array(await file.arrayBuffer());
    if (version !== inspection) return;
    const ext = file.name.split(".").pop().toLowerCase();
    const kind = new Map([["wasm", "wasm"], ["pb", "protobuf"], ["msgpack", "msgpack"], ["mpk", "msgpack"]]).get(ext);
    useBytes(bytes, file.name, kind);
  } catch { notice("Could not read the selected file.", true); }
}
get("choose").onclick = () => get("file").click();
get("file").onchange = e => {
  loadFile(e.target.files[0]);
  e.target.value = "";
};
hex.ondragover = e => { e.preventDefault(); hex.classList.add("drag"); };
hex.ondragleave = () => hex.classList.remove("drag");
hex.ondrop = e => {
  e.preventDefault();
  hex.classList.remove("drag");
  loadFile(e.dataTransfer.files[0]);
};
function framesMenu() {
  const menu = get("frames");
  const visible = frames.filter(e => !e.target || e.target === target);
  menu.disabled = !visible.length;
  menu.replaceChildren(new Option(visible.length ? "Captured frames" : "No captured frames", ""));
  for (const e of visible) menu.add(new Option("#" + e.sequence + "  " + e.name, e.sequence));
}
framesMenu();
get("frames").onblur = framesMenu;
get("frames").onchange = e => {
  const frame = frames.find(f => f.sequence === Number(e.target.value) && (!f.target || f.target === target));
  if (!frame) return;
  try {
    const {base64, format} = frame.data;
    if (!["wasm", "protobuf", "msgpack"].includes(format)) throw new Error();
    useBytes(Uint8Array.from(atob(base64), ch => ch.charCodeAt(0)), frame.name, format);
    captured = true;
  } catch { notice("The frame has no decodable payload.", true); }
};
function preview(bytes) {
  get("size").textContent = bytes.length.toLocaleString() + " bytes";
  const dump = [];
  for (let offset = 0; offset < Math.min(bytes.length, 4096); offset += 8) {
    const part = Array.from(bytes.subarray(offset, offset + 8));
    const text = part.map(n => n > 31 && n <= 126 ? String.fromCharCode(n) : ".").join("");
    const values = part.map(n => n.toString(16).padStart(2, "0")).join(" ");
    dump.push(offset.toString(16).padStart(6, "0") + "   " + values.padEnd(23) + "   " + text);
  }
  if (bytes.length > 4096) dump.push("Showing the first 4,096 bytes.");
  get("dump").textContent = dump.join("\n");
}
get("decode").onsubmit = async e => {
  e.preventDefault();
  const version = ++inspection;
  let bytes = binary;
  if (!bytes) {
    const text = hex.value.replace(/\s/g, "");
    if (!text || text.length % 2 || text.length > 2 * maxBytes || /[^a-fA-F0-9]/.test(text)) {
      notice("Enter complete hexadecimal byte pairs, up to 10 MiB.", true);
      return;
    }
    bytes = new Uint8Array(text.length / 2);
    for (let i = 0; i < bytes.length; i++) bytes[i] = parseInt(text.slice(i * 2, i * 2 + 2), 16);
  }
  preview(bytes);
  const output = get("decoded");
  output.textContent = "Decoding…";
  notice();
  try {
    const result = await api("inspect?format=" + format.value, bytes);
    if (version === inspection) output.replaceChildren(jsonTree(result));
  } catch (err) {
    if (version === inspection) output.replaceChildren(empty("Decode failed", err.message));
  }
};

function showBranches(list) {
  get("branch-count").textContent = list.length;
  const table = get("branch-list"), host = get("dag");
  table.replaceChildren();
  host.replaceChildren();
  if (!list.length) {
    host.append(empty("No branch history", target ? "Run voodoo branch fork <name> to create a branch." : "Connect a target to see its history."));
    table.append(empty("No branches", "Branches available for checkout will appear here."));
    return;
  }
  const positions = new Map(), lanes = [];
  for (const branch of list) {
    const row = make("div", "item");
    const parents = branch.parents || [];
    row.append(icon("branches"), titleLine(branch.name, parents.length ? "From " + parents.join(" + ") : "Root branch"));
    if (branch.current) row.append(make("span", "tag good", "Current"));
    else row.append(button("Check out", () => confirmChange("checkout", branch.name)));
    table.append(row);
    const depth = parents.reduce((n, p) => Math.max(n, (positions.get(p)?.depth ?? -1) + 1), 0);
    const lane = lanes[depth] || 0;
    lanes[depth] = lane + 1;
    positions.set(branch.name, {depth, x: 18 + depth * 212, y: 24 + lane * 78});
  }
  const width = lanes.length * 212, height = lanes.reduce((a, b) => Math.max(a, b), 0) * 78 + 12;
  const view = svg("svg", {width, height, role: "img", "aria-label": "Branch ancestry, from left to right", class: "diagram"});
  for (const branch of list) {
    const {x, y} = positions.get(branch.name);
    for (const id of branch.parents || []) {
      const from = positions.get(id);
      if (!from) continue;
      const start = from.x + 160, mid = (start + x) / 2;
      const path = start < x
        ? ["M", start, from.y + 19, "C", mid, from.y + 19, mid, y + 19, x, y + 19]
        : ["M", from.x + 80, from.y, "V", from.y - 12, "H", x + 80, "V", y];
      view.append(svg("path", {d: path.join(" ")}));
    }
  }
  for (const branch of list) {
    const {x, y} = positions.get(branch.name);
    const group = svg("g", {transform: "translate(" + x + " " + y + ")"});
    if (branch.current) group.classList.add("active");
    const label = svg("text", {x: 30, y: 24});
    label.textContent = branch.name.length > 15 ? branch.name.slice(0, 14) + "…" : branch.name;
    const title = svg("title", {});
    title.textContent = branch.name;
    group.append(title, svg("rect", {width: 160, height: 38, rx: 7}), svg("circle", {cx: 16, cy: 19, r: 4}), label);
    view.append(group);
  }
  host.append(view);
}
function undoButton(mod) {
  const active = target;
  const undo = button("Undo", async () => {
    if (changing || target !== active) return;
    if (!mod.instance) return confirmChange("undo", mod.id);
    changing = true;
    undo.disabled = true;
    try {
      await api("undo", {target: active, name: mod.id, instance: mod.instance});
      if (target === active) {
        notice("Removed " + mod.id);
        await loadPanel();
        refresh(false);
      }
    } catch (err) {
      if (target === active) {
        report(err);
        await loadPanel();
      }
    } finally {
      changing = false;
      undo.disabled = false;
    }
  }, "undo");
  undo.className = "danger";
  undo.setAttribute("aria-label", "Undo " + mod.id);
  return undo;
}
function showMods(list) {
  get("mod-count").textContent = list.length;
  const table = get("mod-list");
  table.replaceChildren();
  if (!list.length) table.append(empty("No active mods", target ? "Apply a mod to see its priority and capabilities." : "Connect a target to inspect its mods."));
  for (const mod of list) {
    const row = make("div", "item");
    const description = titleLine(mod.name || mod.id, [mod.id, mod.version].filter(Boolean).join(" · "));
    if (mod.capabilities?.length) {
      const caps = make("div", "caps");
      for (const name of mod.capabilities) caps.append(make("span", "tag", name));
      description.append(caps);
    }
    const undo = undoButton(mod);
    const priority = make("span", "count", mod.priority);
    priority.title = "Priority";
    row.append(priority, description, undo);
    table.append(row);
  }
}
let changing = false;
function confirmChange(action, name) {
  const undo = action === "undo";
  confirmDialog(undo ? "Undo this mod?" : "Check out this branch?", undo
    ? "Remove “" + name + "” from " + target + ". Other mods will stay active."
    : "Restore “" + name + "” on " + target + ". This changes the live state of the target.",
    undo ? "Undo mod" : "Check out", async active => {
      await api(action, {target: active, name});
      notice(undo ? "Mod removed" : "Branch checked out");
      await loadPanel();
    });
}
function confirmDialog(title, description, label, run) {
  if (changing || !target) return;
  const active = target, dialog = get("confirm");
  get("confirm-title").textContent = title;
  get("confirm-text").textContent = description;
  get("accept").textContent = label;
  dialog.returnValue = "";
  dialog.onclose = async () => {
    if (dialog.returnValue !== "ok") return;
    if (active !== target) return notice("The active target changed. Select it again.", true);
    changing = true;
    notice("Applying change…");
    try {
      await run(active);
    } catch (err) {
      report(err);
    } finally {
      changing = false;
    }
  };
  dialog.showModal();
}

const labs = createLabs({get, make, svg, button, empty, api, notice, report, jsonTree, confirmDialog, showNodes, scope});
const drivers = createDrivers({get, make, button, svg, empty, titleLine, showNodes, api, report, undo: undoButton,
  current: () => ({target, drivers: targets.find(t => t.id === target)?.drivers || [], events: logs.bus.rows})
});
