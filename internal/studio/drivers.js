// Display only Studio's public projection. Raw field values, action arguments
// and undo handles never belong in this view, even when inspecting an event.
const labels = new Map([
  ["native", "Native"], ["gfx", "Graphics"], ["vm", "VM"], ["net", "Network"]
]);
const topics = new Set(["native.rollback", "gfx.swap", "vm.watch", "vm.mutate", "net.trace"]);

export function driverEvent(event) {
  const data = event.data;
  return event.kind === "bus" && topics.has(event.name) && data?.event === event.name &&
    data.driver === event.name.split(".")[0] && Number.isSafeInteger(data.sequence);
}

export function rgba(value) {
  if (!Array.isArray(value) || value.length !== 4 ||
      !value.every(v => Number.isInteger(v) && v >= 0 && v <= 255)) return "";
  return "#" + value.map(v => v.toString(16).padStart(2, "0")).join("").toUpperCase();
}

export function ruleLabel(rule) {
  if (!["http", "ws", "both"].includes(rule?.scope) ||
      ![rule.fromBytes, rule.toBytes].every(n => Number.isSafeInteger(n) && n >= 0)) return "Redacted";
  const scope = {http: "HTTP", ws: "WebSocket", both: "HTTP + WebSocket"}[rule.scope];
  return scope + " · " + rule.fromBytes + " B → " + rule.toBytes + " B";
}

export function createDrivers({get, make, button, svg, empty, titleLine, showNodes, api, report, undo, current}) {
  const state = get("driver-state");
  const list = get("driver-list");
  const tree = get("graph-tree");
  let timer, generation = 0, loading = false, dirty = false, active = "";
  let previous = "", previousMods = "", previousList = "", lastEvent = 0;
  const count = n => n === 1 ? "1 object" : n + " objects";
  const read = (node, key) => node.cells?.find(c => c.name === key)?.value;

  function renderGraph(nodes, connected) {
    const objects = nodes.filter(node => node.kind === "vdp" && labels.has(node.provider));
    const groups = new Map(connected.filter(id => labels.has(id)).map(id => [id, []]));
    for (const node of objects) {
      if (!groups.has(node.provider)) groups.set(node.provider, []);
      groups.get(node.provider).push(node);
    }
    const shape = JSON.stringify(objects.map(n => [n.id, n.parent, n.name, n.role]));
    const listState = JSON.stringify([connected, shape, objects.map(n => read(n, "backend"))]);
    if (listState !== previousList) {
      previousList = listState;
      renderList(groups);
    }
    showNodes(objects, "", shape === previous);
    previous = shape;
    renderPreviews(objects.find(n => n.provider === "gfx"), objects.find(n => n.provider === "net"));
  }

  function renderList(groups) {
    const rows = [];
    for (const [id, nodes] of groups) {
      const root = nodes.find(n => !n.parent) || nodes[0];
      const backend = root && read(root, "backend");
      const jump = button("", () => {
        showNodes(null, root.id);
        get("node-info").scrollIntoView({block: "nearest"});
      }, "right");
      jump.disabled = !root;
      jump.append(titleLine(labels.get(id), [id, backend && backend !== "[redacted]" ? backend : "", count(nodes.length)].filter(Boolean).join(" · ")));
      rows.push(jump);
    }
    list.replaceChildren(...rows);
    get("driver-count").textContent = groups.size;
    if (!rows.length) list.append(empty("No universal drivers", active ?
      "Connect native, gfx, vm or net. Other VDP drivers appear in Semantic graph." :
      "Connect a driver with voodoo vdp connect, then choose Refresh."));
  }

  function renderPreviews(pipeline, loop) {
    get("driver-previews").hidden = !pipeline && !loop;
    get("driver-shader").hidden = !pipeline;
    get("driver-rules").hidden = !loop;
    if (pipeline) {
      const pixel = read(pipeline, "pixel"), color = rgba(pixel);
      const chip = svg("svg", {viewBox: "0 0 44 44", "aria-hidden": "true"});
      if (color) chip.append(svg("rect", {x: 1, y: 1, width: 42, height: 42, rx: 6, fill: color, stroke: "#59636e"}));
      const wire = read(pipeline, "wireframe");
      const stats = read(pipeline, "stats");
      const mode = typeof wire === "boolean" ? (wire ? "Wireframe" : "Solid") : "";
      const parts = [mode, Number.isInteger(stats?.frames) ? stats.frames + " frames" : "",
        Number.isInteger(stats?.completedFence) ? "Fence " + stats.completedFence : ""];
      get("driver-pixel").replaceChildren(chip, titleLine(color ? "RGBA " + pixel.join(" · ") : "Readback unavailable", parts.filter(Boolean).join(" · ")));
    }
    if (loop) {
      const rules = read(loop, "rules"), counts = read(loop, "server");
      const rows = Array.isArray(rules) ? rules.map(r => make("div", "mono", ruleLabel(r))) : [];
      if (!rows.length) rows.push(make("div", "muted", Array.isArray(rules) ? "No active rules" : "Rules unavailable"));
      if (Number.isInteger(counts?.active)) rows.push(make("small", "muted", counts.active + " active connections"));
      get("driver-transforms").replaceChildren(...rows);
    }
  }

  function renderMods(mods) {
    const installed = mods.filter(m => labels.has(m.driver) && m.instance);
    const next = JSON.stringify(installed);
    if (next === previousMods) return;
    previousMods = next;
    get("driver-mod-count").textContent = installed.length;
    const rows = installed.map(m => {
      const row = make("div", "item");
      row.append(titleLine(m.name || m.id, [m.id, m.driver, m.backend === m.driver ? "" : m.backend].filter(Boolean).join(" · ")), undo(m));
      return row;
    });
    if (!rows.length) rows.push(empty("No driver mods", active ?
      "Manually connected drivers have no mod to undo." : "Connect a target to inspect its driver mods."));
    get("driver-mods").replaceChildren(...rows);
  }

  function drawEvents() {
    if (!active) return;
    const matches = current().events.filter(e => e.target === active && driverEvent(e)).slice(0, 24);
    const latest = matches[0]?.sequence;
    if (latest === lastEvent) return;
    lastEvent = latest;
    const rows = matches.map(e => {
      const row = make("div", "item");
      row.append(make("time", "mono", new Date(e.at).toTimeString().slice(0, 8)),
        make("code", "grow cut", e.name), make("span", "mono", "#" + e.data.sequence));
      return row;
    });
    if (!rows.length) rows.push(empty("Waiting for changes", "Only the time, topic and sequence are shown."));
    get("driver-events").replaceChildren(...rows);
  }

  function schedule(ms) {
    clearTimeout(timer);
    if (!active || document.hidden) return;
    timer = setTimeout(refresh, ms);
  }
  async function refresh() {
    if (!active || document.hidden) return;
    if (loading) { dirty = true; return; }
    const run = generation;
    loading = true;
    dirty = false;
    try {
      const query = "?target=" + encodeURIComponent(active);
      const [nodes, mods] = await Promise.all([api("graph" + query), api("mods" + query)]);
      if (run !== generation) return;
      renderGraph(nodes || [], current().drivers);
      renderMods(mods || []);
      drawEvents();
      state.textContent = "Updated " + new Date().toTimeString().slice(0, 8);
    } catch (err) {
      if (run !== generation) return;
      state.textContent = "Unavailable · retrying";
      renderGraph([], []);
      renderMods([]);
      report(err);
    } finally {
      if (run === generation) {
        loading = false;
        schedule(dirty ? 250 : 3000);
        dirty = false;
      }
    }
  }
  function activate(panel) {
    generation++;
    clearTimeout(timer);
    loading = dirty = false;
    active = panel === "drivers" ? current().target : "";
    const destination = get(panel === "drivers" ? "driver-tree" : "graph-home");
    if (tree.parentElement !== destination) destination.append(tree);
    if (panel !== "drivers") return false;
    previous = previousMods = previousList = "";
    lastEvent = 0;
    renderGraph([], []);
    renderMods([]);
    if (active) drawEvents();
    else get("driver-events").replaceChildren(empty("No driver events", "Connect a target to see changes from its drivers."));
    state.textContent = active ? "Reading…" : "No target selected";
    if (active) refresh();
    return true;
  }
  function changed(e) {
    if (!active || e.target !== active || !driverEvent(e)) return;
    if (loading) dirty = true;
    else if (!dirty) {
      dirty = true;
      schedule(250);
    }
  }
  document.addEventListener("visibilitychange", () => schedule(0));
  return {activate, changed};
}
