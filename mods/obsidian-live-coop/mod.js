const button = voodoo.mount(document.createElement("button"));
const caret = voodoo.mount(document.createElement("span"));
button.dataset.voodooMod = "obsidian-live-coop";
button.type = "button";
button.title = "Share this note with one other Obsidian window in the same vault. Click again to stop.";
button.textContent = "Share this note";
caret.textContent = "Peer";
caret.hidden = true;
caret.className = "v-coop-caret";
voodoo.style(`
  button[data-voodoo-mod="obsidian-live-coop"] {
    position:fixed; bottom:36px; right:20px; z-index:2147483645; border:1px solid #c3a6ff66;
    border-radius:16px; background:#221d36; color:#f0ebff; font:600 12px/1.4 system-ui;
    box-shadow:0 4px 18px #15112638; padding:6px 12px; cursor:pointer; -webkit-app-region:no-drag;
  }
  button[data-voodoo-mod="obsidian-live-coop"]::before {
    content:""; display:inline-block; width:7px; height:7px; background:#bd9dff; border-radius:50%; margin-right:7px;
  }
  button[data-voodoo-mod="obsidian-live-coop"][aria-pressed=true]::before { background:#7df4bb }
  .v-coop-caret { position:fixed; z-index:2147483644; pointer-events:none; background:#7954cf; color:white;
    border-radius:4px 4px 4px 0; font:600 10px/16px system-ui; padding:0 5px; transform:translateY(-100%) }
  .v-coop-caret::after { content:""; position:absolute; top:100%; left:0; width:2px; height:var(--h); background:#9c78f7 }
`);
const limit = 128 * 1024;
async function digest(text) {
  const hash = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(text));
  return btoa(String.fromCharCode(...new Uint8Array(hash)));
}
function active() {
  const ws = window.app?.workspace;
  const view = ws?.activeEditor ?? ws?.activeLeaf?.view;
  if (view?.containerEl?.ownerDocument === document) return view;
  // Pop-outs share a workspace, so activeEditor can belong to another window.
  const local = ws?.getLeavesOfType?.("markdown").filter(l => l.containerEl.ownerDocument === document && l.containerEl.getClientRects().length);
  return local?.length === 1 ? local[0].view : null;
}
let session;
function stop(label = "Share this note") {
  const old = session;
  session = null;
  clearInterval(old?.ticker);
  old?.room?.close();
  button.textContent = label;
  button.setAttribute("aria-pressed", "false");
  caret.hidden = true;
}
voodoo.onCleanup(stop);
function valid(s) {
  if (s !== session) return false;
  const view = active();
  // Obsidian clears the editor before switching file paths. Never send that transient deletion.
  if (view?.file === s.file && view.file.path === s.path && view.data !== null &&
      view.editor === s.editor && view.getMode?.() !== "preview") return true;
  stop();
  return false;
}
function delta(base, next) {
  let from = 0, end = base.length, tail = next.length;
  while (from < end && base[from] === next[from]) from++;
  if (splitsPair(base, from)) from--;
  while (end > from && tail > from && base[end - 1] === next[tail - 1]) { end--; tail--; }
  if (splitsPair(base, end)) { end++; tail++; }
  return { from, end, insert: next.slice(from, tail) };
}
function splitsPair(text, pos) {
  return pos > 0 && pos < text.length && text.codePointAt(pos - 1) > 0xffff;
}
// Both peers compute the same result for disjoint edits. Ambiguous overlaps leave both editors untouched.
function merge(base, a, b) {
  if (a === b || b === base) return a;
  if (a === base) return b;
  let x = delta(base, a), y = delta(base, b);
  if (x.from === y.from && (x.end !== x.from || y.end !== y.from)) return null;
  if (x.from > y.from || (x.from === y.from && x.insert > y.insert)) [x, y] = [y, x];
  if (x.end > y.from) return null;
  return base.slice(0, x.from) + x.insert + base.slice(x.end, y.from) + y.insert + base.slice(y.end);
}
function draw(s) {
  const cm = s.cm;
  const box = (cm?.scrollDOM ?? active()?.containerEl)?.getBoundingClientRect();
  const xy = box && s.pos >= 0 && s.pos <= (cm?.state.doc.length ?? s.editor.getValue().length) &&
    (cm ? cm.coordsAtPos(s.pos) : s.editor.coordsAtPos?.(s.editor.offsetToPos(s.pos)));
  caret.hidden = !xy || xy.top < box.top || xy.bottom > box.bottom || xy.left < box.left || xy.left > box.right;
  if (caret.hidden) return;
  caret.style.left = xy.left + "px";
  caret.style.top = xy.top + "px";
  caret.style.setProperty("--h", xy.bottom - xy.top + "px");
}
function send(s, data) {
  if (!s.room.send(data, { event: "coop", to: s.peer })) stop("Disconnected · retry");
}
async function receive(s, data, msg) {
  if (!s.peer || msg?.from !== s.peer || msg.to !== s.room.self?.id || !data || !valid(s)) return;
  if (data.type === "start") {
    const hash = await s.initial;
    if (!valid(s) || s.ready) return;
    if (data.hash !== hash) return stop("Notes differ · retry");
    s.ready = true;
    button.textContent = "Live · Stop";
    send(s, { type: "start", hash });
    return;
  }
  if (!s.ready) return;
  if (data.type === "cursor" && Number.isInteger(data.pos)) {
    s.pos = data.pos;
    draw(s);
  } else if (data.type === "ack" && s.flight && s.flight.id === data.id) {
    s.base = s.flight.text;
    s.flight = null;
  } else if (data.type === "edit") {
    const { from, end, insert, id } = data;
    if (!Number.isInteger(from) || !Number.isInteger(end) || from < 0 || from > end || end > s.base.length ||
        splitsPair(s.base, from) || splitsPair(s.base, end) || typeof insert !== "string" ||
        insert.length > limit || !insert.isWellFormed() || id !== s.received + 1) return stop("Out of sync · retry");
    const remote = s.base.slice(0, from) + insert + s.base.slice(end);
    const local = s.editor.getValue();
    const next = merge(s.base, local, remote);
    const shared = s.flight ? merge(s.base, s.flight.text, remote) : remote;
    if (next == null || shared == null || next.length > limit || shared.length > limit ||
        remote.length > limit || local.length > limit || s.cm?.composing) return stop("Conflict · paused");
    if (next !== local) {
      const change = delta(local, next);
      s.editor.replaceRange(change.insert, s.editor.offsetToPos(change.from), s.editor.offsetToPos(change.end));
      if (s.editor.getValue() !== next) return stop("Editor changed · retry");
    }
    if (s.flight) s.flight.text = shared;
    s.base = shared;
    s.received = id;
    draw(s);
    send(s, { type: "ack", id });
  }
}
function tick(s) {
  if (!valid(s) || !s.peer || s.cm?.composing) return;
  const now = performance.now();
  if (!s.ready || s.flight) {
    if (now - s.sentAt > 5000) stop("No response · retry");
    return;
  }
  const ed = s.editor;
  const pos = s.cm?.state.selection.main.head ?? ed.posToOffset(ed.getCursor());
  if (pos !== s.lastPos) {
    send(s, { type: "cursor", pos });
    s.lastPos = pos;
  }
  if (s.cm && s.cm.state.doc === s.doc) return;
  if (s.typedAt && now - s.typedAt < 65 && now - s.sentAt < 320) return;
  s.doc = s.cm?.state.doc;
  const text = ed.getValue();
  if (text.length > limit) return stop("Note too long");
  if (text === s.base) return;
  s.flight = { id: ++s.sent, text };
  s.sentAt = now;
  send(s, { type: "edit", id: s.sent, ...delta(s.base, text) });
}
voodoo.listen(document, "input", e => {
  if (session?.cm?.dom.contains(e.target)) session.typedAt = performance.now();
}, true);
voodoo.listen(button, "click", async () => {
  if (session) return stop();
  const view = active(), editor = view?.editor, path = view?.file?.path;
  const cm = editor?.cm?.state?.doc && editor.cm.dom && editor.cm.coordsAtPos ? editor.cm : null;
  const vault = window.app?.vault?.adapter?.getBasePath?.();
  if (!path || !vault || view.data === null || !editor?.replaceRange || !editor.getValue || !editor.getCursor || !editor.offsetToPos || !editor.posToOffset ||
      view.getMode?.() === "preview" || (cm && cm.dom.ownerDocument !== document)) return stop("Open an editable note");
  if (editor.getValue().length > limit) return stop("Note too long");
  const s = session = { editor, cm, path, file: view.file, pos: -1, sent: 0, received: 0 };
  button.textContent = "Waiting · Stop";
  button.setAttribute("aria-pressed", "true");
  try {
    const note = await digest(vault + "\0" + path);
    if (!valid(s)) return;
    const room = s.room = voodoo.room("obsidian-coop", { meta: { note } });
    room.on("peers", () => {
      if (!valid(s)) return;
      const matches = room.peers().filter(p => p.id !== room.self?.id && p.app === voodoo.app && p.meta?.note === note);
      if (matches.length > 1) return stop("Room full · retry");
      if (s.peer && matches[0]?.id !== s.peer) return stop("Peer left · retry");
      if (s.peer || !matches.length) return;
      s.peer = matches[0].id;
      s.base = editor.getValue();
      s.sentAt = performance.now();
      if (s.base.length > limit) return stop("Note too long");
      s.initial = digest(s.base);
      s.initial.then(hash => { if (valid(s)) send(s, { type: "start", hash }); })
        .catch(() => { if (session === s) stop("Editor unavailable"); });
    });
    room.on("coop", (data, msg) => receive(s, data, msg).catch(() => { if (session === s) stop("Editor unavailable"); }));
    room.on("close", () => { if (session === s) stop("Disconnected · retry"); });
    s.ticker = setInterval(() => {
      try { tick(s); } catch { if (session === s) stop("Editor unavailable"); }
    }, 90);
  } catch { if (session === s) stop("Sidecar unavailable · retry"); }
});
function redraw() {
  if (session?.ready && valid(session)) draw(session);
}
voodoo.listen(document, "scroll", redraw, true);
voodoo.listen(window, "resize", redraw);
