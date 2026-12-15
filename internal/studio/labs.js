const ops = {
  trigger: ["apply", "bus", "graph", "uia", "vdp", "timer"],
  transform: ["predicate", "proto", "wasm"],
  action: ["bus.publish", "graph.write", "graph.invoke", "uia.action", "layer", "ghost", "shader"]
};
const presets = {
  bus: "score.updated", timer: "2s", vdp: "volume", predicate: "data.score >= 10",
  "bus.publish": {topic: "studio.pulse", data: {source: "Studio"}},
  "graph.write": {node: "cdp/status", name: "text", value: "Ready"},
  "graph.invoke": {node: "cdp/control", name: "toggle"},
  "uia.action": {action: "set-value", selector: "[role=edit]", value: "Ready"},
  layer: {text: "Connected", width: 280, height: 60},
  ghost: {action: "key", name: "Space"},
  shader: {canvas: "c1", pass: "xray"}
};
const info = {
  apply: "Runs once when the mod is applied.",
  bus: "Subscribe to a named voodoo.bus topic.",
  graph: "Listen for changes from connected graph providers.",
  uia: "Listen for changes from an attached UI Automation provider.",
  vdp: "Enter a state cell name from a connected driver.",
  timer: "Choose an interval from 10ms to 24h.",
  predicate: "Compare a field to a string, number or boolean. For example, data.score >= 10.",
  proto: "Decode a base64 Protobuf payload from a bus or VDP trigger before filtering.",
  wasm: "Inspect a base64 WebAssembly module from a bus or VDP trigger before filtering.",
  "bus.publish": "Omit data to forward the incoming payload. A selector can filter a graph or UIA trigger.",
  "graph.write": "Use a node ID in the arguments or a selector that matches exactly one node.",
  "graph.invoke": "Invoke a reversible action on one node. Omit node when using a selector.",
  "uia.action": "Authorize the target first with voodoo uia query --pid N --allow-mod MOD_ID. Use a node or selector in the arguments.",
  layer: "Overlay text or $data for the incoming payload. For a local target, inspect its native controls first.",
  ghost: "Send a key, text or click to the selected tab. Input already delivered cannot be withdrawn.",
  shader: "Use a canvas ID from Shader Lab. The mod owns this patch until undo."
};

export function createLabs({get, make, svg, button, empty, api, notice, report, jsonTree, confirmDialog, showNodes, scope}) {
  let panel, target, generation = 0, poll, preview;
  const send = (path, body = {}) => api(path + "?target=" + encodeURIComponent(target), body);
  function run(task, done) {
    const current = generation;
    return task.then(result => { if (current === generation) done(result); })
      .catch(err => { if (current === generation) report(err); });
  }
  function download(name, value) {
    const link = make("a");
    link.download = name;
    link.href = URL.createObjectURL(new Blob([value], {type: "application/octet-stream"}));
    link.click();
    setTimeout(() => URL.revokeObjectURL(link.href), 1000);
  }
  function activate(next) {
    generation++;
    clearTimeout(poll);
    clearTimeout(preview);
    queue.clear();
    panel = next;
    if (target !== scope.value) {
      target = scope.value;
      get("watch-state").textContent = target ? "Check the selected target" : "Select a target";
      get("uia-pid").value = get("uia-selector").value = get("package-path").value = "";
      get("package-result").hidden = true;
      get("trace-filter").value = "";
      traceKey = undefined;
      setTrace({});
      passes.clear();
      inspect([]);
      inspected = false;
    }
    for (const id of ["watch-status", "uia-query", "package-verify", "shader-inspect", "shader-reload", "shader-undo"]) {
      get(id).disabled = !target;
    }
    if (next === "blueprint") {
      drawBoard();
      editBlock();
      validate();
    } else if (next === "trace") {
      setTrace(trace);
      if (target) refreshTrace();
    } else if (next === "shader") {
      if (inspected) refreshShader();
    } else return false;
    if (!target) notice("Connect a target, then choose Refresh.");
    return true;
  }
  get("watch-status").onclick = () => run(send("watch/status"), list => {
    get("watch-state").textContent = list?.map(w => w.status + " · generation " + w.generation + " · " + w.rule.mods.length + " mods").join(", ") || "No active watch";
  });
  get("uia-query").onclick = () => {
    const pid = get("uia-pid").valueAsNumber;
    if (!Number.isInteger(pid) || pid <= 0 || pid > 4294967295) return notice("Enter a process ID.", true);
    run(send("uia/query", {pid, selector: get("uia-selector").value.trim()}), data => {
      showNodes(data || []);
      notice("Showing scoped UIA results");
    });
  };
  get("package-verify").onclick = () => {
    const path = get("package-path").value.trim();
    if (!path) return notice("Enter a local package path.", true);
    get("package-result").hidden = true;
    run(send("package/verify", {path}), data => {
      get("package-result").replaceChildren(jsonTree(data));
      get("package-result").hidden = false;
      notice("Package verified");
    });
  };

  const board = get("bp-board"), from = get("bp-source"), operation = get("bp-op");
  let blocks, selected, nextID, drag, pending, revision = 0, verified;
  function reset() {
    blocks = [
      {id: "clock", kind: "trigger", op: "timer", x: 56, y: 72, value: "2s"},
      {id: "pulse", kind: "action", op: "bus.publish", x: 390, y: 72, args: JSON.stringify(presets["bus.publish"], null, 2), input: "clock"}
    ];
    nextID = 1;
    selected = blocks[0];
    pending = null;
    get("bp-id").value = "studio-signal";
    get("bp-priority").value = 0;
    drawBoard();
    editBlock();
    validate();
  }
  function spec() {
    const priority = get("bp-priority").valueAsNumber;
    if (!Number.isInteger(priority)) throw Error("Enter an integer priority.");
    return {
      target, id: get("bp-id").value.trim(), priority,
      nodes: blocks.map(({input, args, ...b}) => args === undefined ? b : {...b, args: JSON.parse(args)}),
      edges: blocks.filter(b => b.input).map(b => ({from: b.input, to: b.id}))
    };
  }
  function validate() {
    clearTimeout(preview);
    const version = ++revision;
    verified = null;
    const tag = get("bp-validation"), output = get("bp-manifest");
    get("bp-apply").disabled = get("bp-download").disabled = true;
    output.textContent = target ? "" : "Connect a target to validate the blueprint and preview mod.toml.";
    tag.textContent = target ? "Checking…" : "No target";
    tag.className = "tag";
    if (panel !== "blueprint" || !target) return;
    preview = setTimeout(async () => {
      try {
        const data = spec();
        const {manifest} = await send("blueprint/compile", data);
        if (version !== revision || target !== data.target) return;
        verified = data;
        output.textContent = manifest;
        tag.textContent = "Validated";
        tag.className = "tag good";
        get("bp-apply").disabled = get("bp-download").disabled = false;
      } catch (err) {
        if (version !== revision) return;
        output.textContent = err.message;
        tag.textContent = "Invalid";
        tag.className = "tag bad";
      }
    }, 160);
  }
  get("bp-id").oninput = get("bp-priority").oninput = validate;
  get("bp-download").onclick = () => download("mod.toml", get("bp-manifest").textContent);
  get("bp-apply").onclick = () => {
    const data = verified;
    if (!data || data.target !== target) return;
    confirmDialog("Apply this blueprint?", "Install “" + data.id + "” on " + target + " with the capabilities in the preview.", "Apply mod", async () => {
      if (data !== verified) throw Error("The blueprint changed. Review the preview again.");
      await send("blueprint/apply", data);
      notice("Installed " + data.id + ". Undo it in Mod stack.");
    });
  };
  get("bp-reset").onclick = reset;
  for (const [kind, names] of Object.entries(ops)) {
    const group = make("optgroup");
    group.label = kind;
    for (const op of names) group.append(new Option(op, op));
    get("bp-add").append(group);
  }
  get("bp-add").value = "predicate";
  function setOp(op) {
    selected.op = op;
    delete selected.value;
    delete selected.args;
    delete selected.selector;
    if (selected.kind === "action") selected.args = JSON.stringify(presets[op], null, 2);
    else if (presets[op]) selected.value = presets[op];
    drawBoard();
    editBlock();
    validate();
  }
  get("bp-new").onclick = () => {
    if (blocks.length >= 128) return notice("Maximum 128 blocks.", true);
    const op = get("bp-add").value;
    const kind = Object.keys(ops).find(k => ops[k].includes(op));
    const prior = selected;
    selected = {id: "block" + nextID++, kind, op, x: 48 + 236 * Object.keys(ops).indexOf(kind), y: 24};
    while (blocks.some(b => Math.abs(b.x - selected.x) < 186 && Math.abs(b.y - selected.y) < 92)) selected.y += 108;
    if (kind !== "trigger" && prior && prior.kind !== "action") {
      selected.input = prior.id;
      if (kind === "transform") for (const b of blocks) if (b.input === prior.id) b.input = selected.id;
    }
    blocks.push(selected);
    setOp(op);
    board.parentNode.scrollTo({left: selected.x - 36, top: selected.y - 52});
  };
  get("bp-delete").onclick = () => {
    blocks = blocks.filter(b => b !== selected);
    for (const b of blocks) if (b.input === selected.id) b.input = selected.input;
    pending = null;
    selected = blocks[0];
    drawBoard();
    editBlock();
    validate();
  };
  operation.onchange = () => setOp(operation.value);
  from.onchange = () => { selected.input = from.value; drawBoard(); validate(); };
  function editBlock() {
    get("bp-delete").disabled = !selected;
    get("bp-editor").hidden = !selected;
    get("bp-kind").textContent = selected?.kind || "Add a block";
    if (!selected) return;
    const {kind, op, input} = selected;
    operation.replaceChildren(...ops[kind].map(o => new Option(o, o)));
    operation.value = op;
    from.parentNode.hidden = kind === "trigger";
    from.replaceChildren(new Option("Disconnected", ""));
    for (const b of blocks) if (b !== selected && b.kind !== "action") from.add(new Option(b.op + " · " + b.id, b.id));
    from.value = input || "";
    get("bp-help").textContent = info[op];
    get("bp-label").textContent = {bus: "Topic", timer: "Interval", vdp: "State cell", predicate: "Condition"}[op];
    for (const key of ["args", "value", "selector"]) {
      const field = get("bp-" + key);
      field.parentNode.hidden = key === "selector" ? !["graph.write", "graph.invoke", "bus.publish"].includes(op) : selected[key] === undefined;
      field.value = selected[key] || "";
      field.oninput = () => { selected[key] = field.value; drawBoard(); validate(); };
    }
  }
  const find = id => blocks.find(b => b.id === id);
  function link(a, b) {
    if (!a || !b || b.kind === "trigger" || a.kind === "action" || a === b) return;
    b.input = a.id;
    selected = b;
    pending = null;
    editBlock();
    validate();
  }
  function drawBoard() {
    const width = Math.max(640, ...blocks.map(b => b.x + 224));
    const height = Math.max(222, ...blocks.map(b => b.y + 108));
    board.setAttribute("width", width);
    board.setAttribute("height", height);
    const output = document.createDocumentFragment();
    const byID = new Map(blocks.map(b => [b.id, b]));
    function wire(a, x, y, kind = "link") {
      const start = a.x + 184, mid = Math.max(34, (x - start) / 2);
      output.append(svg("path", {class: kind, d: ["M", start, a.y + 40, "C", start + mid, a.y + 40, x - mid, y, x, y].join(" ")}));
    }
    for (const b of blocks) if (byID.has(b.input)) wire(byID.get(b.input), b.x, b.y + 40);
    if (drag?.port) wire(drag.b, drag.x, drag.y, "link loose");
    for (const b of blocks) {
      const card = svg("g", {transform: "translate(" + b.x + " " + b.y + ")", "data-id": b.id, tabindex: 0, role: "button",
        "aria-label": b.kind + " " + b.op + " " + b.id, class: b.kind + (selected === b ? " active" : "")});
      card.append(svg("rect", {width: 184, height: 80, rx: 10}));
      for (const [y, text] of [[21, b.kind.toUpperCase()], [44, b.op], [64, b.value || b.id]]) {
        const label = svg("text", {x: 15, y});
        label.textContent = text.length > 21 ? text.slice(0, 20) + "…" : text;
        card.append(label);
      }
      if (b.kind !== "trigger") card.append(svg("circle", {cx: 0, cy: 40, r: 7, "data-port": "input"}));
      if (b.kind !== "action") card.append(svg("circle", {cx: 184, cy: 40, r: 7, "data-port": "output", class: pending === b ? "ready" : ""}));
      output.append(card);
    }
    board.replaceChildren(output);
  }
  board.onkeydown = e => {
    if (!["Enter", " "].includes(e.key)) return;
    e.preventDefault();
    selected = find(e.target.dataset.id);
    drawBoard();
    editBlock();
    board.querySelector(".active")?.focus();
  };
  board.onpointerdown = e => {
    if (e.button !== 0 || !e.isPrimary) return;
    const b = find(e.target.closest("[data-id]")?.dataset.id);
    const port = e.target.dataset.port;
    if (port === "input" && pending) link(pending, b);
    else if (b) {
      board.setPointerCapture(e.pointerId);
      selected = b;
      pending = null;
      const rect = board.getBoundingClientRect();
      drag = {b, port: port === "output", x: e.clientX - rect.left, y: e.clientY - rect.top, dx: e.clientX - rect.left - b.x, dy: e.clientY - rect.top - b.y};
    } else pending = null;
    drawBoard();
    editBlock();
  };
  board.onpointermove = e => {
    if (!drag || !e.isPrimary) return;
    const rect = board.getBoundingClientRect();
    drag.x = e.clientX - rect.left;
    drag.y = e.clientY - rect.top;
    if (!drag.port) {
      drag.b.x = Math.max(12, Math.round((drag.x - drag.dx) / 8) * 8);
      drag.b.y = Math.max(12, Math.round((drag.y - drag.dy) / 8) * 8);
    }
    drawBoard();
  };
  board.onpointerup = e => {
    if (!drag || !e.isPrimary) return;
    if (drag.port) {
      pending = drag.b;
      const drop = document.elementFromPoint(e.clientX, e.clientY);
      link(pending, find(drop?.closest("[data-id]")?.dataset.id));
    }
    drag = null;
    drawBoard();
  };
  board.onpointercancel = () => { drag = null; drawBoard(); };
  reset();

  let trace = {}, selectedEvent, pinnedEvent, traceKey, traceRequest = 0;
  function setTrace(data) {
    trace = data;
    const events = data.events || [], spans = data.spans || [];
    get("trace-start").disabled = !target || Boolean(data.recording);
    get("trace-stop").disabled = !data.recording;
    get("trace-window").disabled = !target || Boolean(data.recording);
    get("trace-filter").disabled = !target;
    get("trace-save").disabled = !events.length;
    const state = get("trace-state");
    state.textContent = data.recording ? "Recording" : events.length ? "Stopped" : "Idle";
    state.className = data.recording ? "tag good" : "tag";
    get("trace-stats").textContent = events.length + " events  ·  " + spans.length + " spans  ·  " + (data.dropped || 0) + " dropped. Edges show timing correlations.";
    const key = [data.recording, events.length, events.at(-1)?.id, events.at(-1)?.count, events.at(-1)?.at, data.dropped].join("/");
    if (key === traceKey) return;
    traceKey = key;
    if (!events.some(e => e.id === pinnedEvent)) {
      pinnedEvent = undefined;
      const next = data.hints?.at(-1)?.event ?? events.at(-1)?.id;
      if (!next || next !== selectedEvent) selectEvent(next);
    }
    drawTrace();
  }
  function refreshTrace() {
    clearTimeout(poll);
    const version = ++traceRequest;
    return run(send("trace/snapshot"), data => {
      if (version !== traceRequest) return;
      setTrace(data);
      if (data.recording) poll = setTimeout(refreshTrace, 1200);
    });
  }
  function drawTrace() {
    const area = get("trace-events"), term = get("trace-filter").value.toLowerCase().trim();
    const events = new Map((trace.events || []).map(e => [e.id, e]));
    const groups = [], replayable = new Set(trace.hints?.map(h => h.event));
    let count = 0;
    for (const span of (trace.spans || []).slice().reverse()) {
      const links = new Map((span.edges || []).map(edge => [edge.to, edge]));
      const start = Date.parse(events.get(span.root)?.at);
      const group = make("div", "span");
      const rows = span.events.map(id => events.get(id)).filter(e => e && (!term || [e.topic, e.source, e.node].join(" ").toLowerCase().includes(term)));
      for (const e of rows.slice(-Math.max(1, 300 - count))) {
        const edge = links.get(e.id);
        const row = button("", () => selectEvent(pinnedEvent = e.id));
        row.dataset.event = String(e.id);
        row.className = "item" + (edge ? " child" : "") + (selectedEvent === e.id ? " selected" : "");
        const clock = edge ? "+" + (Date.parse(e.at) - start) + " ms" : new Date(e.at).toTimeString().slice(0, 8);
        const line = make("div", "grow");
        line.append(make("strong", "cut", e.topic), make("small", "mono cut", "#" + e.id + (edge ? " ← #" + edge.from + " · " + edge.kind : " · span root")));
        row.append(make("time", "", clock), make("span", "tag cut", e.source), line);
        if (replayable.has(e.id)) row.append(make("span", "tag good", "Wish"));
        if (e.count > 1) row.append(make("span", "count", "×" + e.count));
        group.append(row);
        count++;
      }
      if (group.childElementCount) groups.push(group);
      if (count >= 300) break;
    }
    if (!count) groups.push(term ? empty("No matching events", "Try another topic, source or node.") :
      empty(trace.recording ? "Listening for events" : "No recorded events", target ?
        "Record a trace and interact with the selected target." : "Connect a target to start recording."));
    else if (count >= 300) groups.push(make("p", "footnote", "Showing the latest 300 matches. Export JSON for the full trace."));
    area.replaceChildren(...groups);
  }
  function selectEvent(id) {
    selectedEvent = id;
    const area = get("trace-events");
    area.querySelector(".selected")?.classList.remove("selected");
    if (id) area.querySelector('[data-event="' + Number(id) + '"]')?.classList.add("selected");
    const event = trace.events?.find(e => e.id === id);
    const replayable = trace.hints?.some(hint => hint.event === id);
    get("trace-detail").replaceChildren(event ? jsonTree(event) : empty("No selection", "Select a timeline event."));
    get("trace-wish").disabled = !replayable;
    get("trace-download").disabled = true;
    get("trace-manifest").textContent = replayable ? "Compile this event to preview a Wish manifest." : "Choose a replayable bus event or reversible graph mutation.";
  }
  get("trace-filter").oninput = drawTrace;
  async function record(start) {
    const current = generation;
    // Ignore any snapshot issued before the command. The backend can take
    // time to attach, and a second click must not issue a duplicate request.
    clearTimeout(poll);
    traceRequest++;
    get("trace-start").disabled = get("trace-stop").disabled = get("trace-window").disabled = true;
    get("trace-state").textContent = start ? "Starting…" : "Stopping…";
    try {
      const data = start ? await send("trace/start", {window: Number(get("trace-window").value) * 1e6}) : await send("trace/stop");
      if (current !== generation) return;
      clearTimeout(poll);
      traceRequest++;
      setTrace(start ? {recording: true} : {...data, recording: false});
      if (start) refreshTrace();
    } catch (err) {
      if (current !== generation) return;
      report(err);
      setTrace(trace);
      refreshTrace();
    }
  }
  get("trace-start").onclick = () => record(true);
  get("trace-stop").onclick = () => record(false);
  get("trace-save").onclick = () => download("trace.json", JSON.stringify(trace, null, 2));
  get("trace-wish").onclick = () => {
    const event = selectedEvent;
    run(send("trace/wish", {event}), result => {
      if (event !== selectedEvent) return;
      get("trace-manifest").textContent = result.manifest;
      get("trace-download").disabled = false;
      notice("Wish compiled");
    });
  };
  get("trace-download").onclick = () => download("mod.toml", get("trace-manifest").textContent);

  const canvas = get("shader-canvas"), program = get("shader-program"), stage = get("shader-stage");
  const passes = new Map(), passButtons = get("shader-passes"), queue = new Map();
  let canvases = [], inspected = false, shaderRequest = 0, sending;
  const currentCanvas = () => canvases.find(c => c.id === canvas.value);
  const currentProgram = () => currentCanvas()?.programs?.find(p => p.id === program.value);
  function inspect(list, live = false) {
    const old = canvas.value;
    const ids = new Set(list.map(c => c.id));
    for (const id of passes.keys()) if (!ids.has(id)) passes.delete(id);
    const shape = items => items.map(c => [c.id, c.width, c.height, c.programs?.map(p => p.id)].join("/")).join("|");
    const rebuild = !live || shape(list) !== shape(canvases);
    canvases = list;
    if (rebuild) {
      canvas.replaceChildren(...list.map(c => new Option(c.kind + " · " + c.width + "×" + c.height + " · " + c.id, c.id)));
      if (!list.length) canvas.add(new Option("No canvases", ""));
      if (list.some(c => c.id === old)) canvas.value = old;
      canvas.disabled = !list.length;
      get("shader-count").textContent = list.length + (list.length === 1 ? " canvas" : " canvases");
      selectCanvas();
    }
    get("shader-draws").textContent = currentCanvas() ? currentCanvas().draws.toLocaleString() + " draws" : "";
  }
  function selectCanvas() {
    const programs = currentCanvas()?.programs || [], old = program.value;
    program.replaceChildren(...programs.map(p => new Option("Program " + p.id, p.id)));
    if (programs.some(p => p.id === old)) program.value = old;
    if (!programs.length) program.add(new Option("No shader programs", ""));
    program.disabled = !programs.length;
    get("shader-draws").textContent = currentCanvas() ? currentCanvas().draws.toLocaleString() + " draws" : "";
    showPass();
    selectProgram();
  }
  function selectProgram() {
    showSource();
    const uniforms = currentProgram()?.uniforms || [];
    get("shader-total").textContent = uniforms.length;
    const controls = get("shader-uniforms");
    controls.replaceChildren();
    if (!uniforms.length) {
      const plain = currentCanvas()?.kind === "2d";
      controls.append(plain ? empty("Canvas 2D", "Use a canvas pass above to change this surface.") :
        empty("No active uniforms", target ? "Inspect a WebGL canvas or capture its programs on reload." : "Connect a browser target to inspect a canvas."));
      return;
    }
    let total = 0;
    for (const u of uniforms) {
      const item = make("div", "uniform");
      item.append(make("code", "cut", u.name), make("span", "tag", u.type + (u.size > 1 ? " × " + u.size : "")));
      const values = Array.isArray(u.value) ? u.value.slice() : [u.value];
      if (values.length > 16 || values.some(v => typeof v !== "boolean" && !Number.isFinite(v)) || /sampler/i.test(u.type)) {
        item.append(make("span", "mono", "Read only"));
      } else {
        for (const [i, v] of values.entries()) {
          const field = make("label"), slider = make("input"), value = make("output", "mono", v);
          const bool = /^(bool|bvec)/.test(u.type), integer = /^(u?int|[iu]vec)/.test(u.type);
          const max = Math.max(integer ? 8 : 2, Math.ceil(Math.abs(v) * 1.5));
          slider.type = "range";
          slider.min = bool || u.type.startsWith("u") ? 0 : -max;
          slider.max = bool ? 1 : max;
          slider.step = bool || integer ? 1 : max / 500;
          slider.value = Number(v);
          slider.setAttribute("aria-label", u.name + (values.length > 1 ? " component " + (i + 1) : ""));
          slider.oninput = () => {
            values[i] = bool ? Boolean(slider.valueAsNumber) : slider.valueAsNumber;
            value.textContent = String(values[i]);
            const patch = {mod: "studio-lab", canvas: canvas.value, program: program.value, uniform: u.name, value: values.length === 1 ? values[0] : values.slice()};
            queue.set(JSON.stringify([canvas.value, program.value, u.name]), patch);
            sending ??= flush().finally(() => { sending = null; });
          };
          field.append(slider, value);
          item.append(field);
        }
      }
      controls.append(item);
      total += values.length;
      if (total >= 256) {
        controls.append(make("p", "footnote", "Inspector display limited to 256 uniform components."));
        break;
      }
    }
  }
  async function flush() {
    while (queue.size) {
      const [key, patch] = queue.entries().next().value;
      queue.delete(key);
      await run(send("shader/patch", patch), () => notice("Updated " + patch.uniform));
    }
  }
  function showSource() {
    const text = currentProgram()?.[stage.value];
    stage.disabled = !currentProgram();
    get("shader-source").textContent = text || (!target ? "Connect a browser target to view shader source." :
      currentCanvas()?.kind === "2d" ? "Canvas 2D has no GLSL source." : "No source captured. Try Capture on reload.");
  }
  function showPass() {
    for (const b of passButtons.querySelectorAll("button")) {
      b.disabled = !currentCanvas();
      b.setAttribute("aria-pressed", passes.get(canvas.value) === b.dataset.pass);
    }
  }
  canvas.onchange = selectCanvas;
  program.onchange = selectProgram;
  stage.onchange = showSource;
  for (const [pass, label] of Object.entries({xray: "X-Ray", wireframe: "Wireframe", edge: "Edge", crt: "CRT", thermal: "Thermal", tint: "Tint"})) {
    const b = button(label, () => {
      const id = canvas.value, mod = "studio-pass." + id, remove = passes.get(id) === pass;
      passButtons.inert = true;
      const task = remove ? send("shader/undo", {name: mod}) : send("shader/patch", {mod, canvas: id, pass});
      run(task, () => {
        if (remove) passes.delete(id);
        else passes.set(id, pass);
        showPass();
        notice(remove ? "Pass removed" : label + " enabled");
      }).finally(() => { passButtons.inert = false; });
    });
    b.dataset.pass = pass;
    passButtons.append(b);
  }
  function refreshShader(live = false) {
    clearTimeout(poll);
    if (live && document.hidden) {
      poll = setTimeout(() => refreshShader(true), 1800);
      return;
    }
    const version = ++shaderRequest;
    return run(send("shader/inspect"), list => {
      if (version !== shaderRequest) return;
      inspected = true;
      inspect(list || [], live);
      poll = setTimeout(() => refreshShader(true), 1800);
    });
  }
  get("shader-inspect").onclick = () => refreshShader();
  get("shader-reload").onclick = () => confirmDialog("Reload the target?", "Capture shader sources before the page runs. Unsaved page state may be lost.", "Reload", async () => {
    const version = generation;
    await send("shader/install", {reload: true});
    if (version !== generation) return;
    passes.clear();
    if (panel === "shader") {
      clearTimeout(poll);
      poll = setTimeout(refreshShader, 850);
    }
    notice("Capture installed");
  });
  get("shader-undo").onclick = async () => {
    const active = target, version = generation;
    queue.clear();
    get("panel-shader").inert = true;
    try {
      await sending;
      if (generation !== version) return;
      const names = ["studio-lab", ...canvases.map(c => "studio-pass." + c.id)];
      for (const name of names) {
        if (active !== target) return;
        await send("shader/undo", {name});
      }
      if (generation !== version) return;
      passes.clear();
      showPass();
      notice("Lab edits restored");
      if (inspected) refreshShader();
    } catch (err) {
      if (generation === version) report(err);
    } finally {
      get("panel-shader").inert = false;
    }
  };

  function changed(name) {
    if (panel !== "trace" || !name.startsWith("trace.")) return;
    clearTimeout(poll);
    poll = setTimeout(refreshTrace, 250);
  }
  activate("activity");
  return {activate, changed};
}
