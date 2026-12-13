const SLOT = "fusion-vault";
const appName = voodoo.app || "app";
const seenIds = new Set();
let items = [];
let open = false;

function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = String(text);
  return n;
}

voodoo.style(`
  .vf-root { position: fixed; left: 16px; bottom: 16px; z-index: 2147483646; font: 12px/1.35 system-ui, sans-serif; color: #f1f5f9; }
  .vf-pill { cursor: pointer; display: inline-flex; align-items: center; gap: 7px; padding: 7px 11px; border-radius: 999px; background: rgba(15,18,28,.93); border: 1px solid rgba(139,92,246,.55); box-shadow: 0 8px 24px rgba(0,0,0,.45); }
  .vf-badge { background: #7c3aed; color: #fff; font-weight: 700; font-size: 10px; padding: 1px 6px; border-radius: 999px; }
  .vf-deck { display: none; margin-top: 8px; width: 320px; background: rgba(15,18,28,.96); border: 1px solid rgba(255,255,255,.15); border-radius: 12px; padding: 10px; box-shadow: 0 14px 36px rgba(0,0,0,.55); backdrop-filter: blur(10px); }
  .vf-deck.open { display: flex; flex-direction: column; gap: 8px; }
  .vf-bar { display: flex; gap: 6px; align-items: center; }
  .vf-bar input, .vf-bar select { flex: 1; min-width: 0; background: rgba(0,0,0,.38); color: #f8fafc; border: 1px solid rgba(255,255,255,.16); border-radius: 7px; padding: 5px 7px; font-size: 12px; }
  .vf-btn { cursor: pointer; background: rgba(124,58,237,.24); color: #f5f3ff; border: 1px solid rgba(139,92,246,.5); border-radius: 7px; padding: 4px 8px; font-size: 11px; font-weight: 600; }
  .vf-btn:hover { background: rgba(124,58,237,.45); }
  .vf-feed { display: flex; flex-direction: column; gap: 5px; max-height: 150px; overflow: auto; }
  .vf-card { background: rgba(255,255,255,.05); border: 1px solid rgba(255,255,255,.1); border-radius: 8px; padding: 6px 8px; display: flex; justify-content: space-between; align-items: flex-start; gap: 6px; }
  .vf-card-txt { font-size: 11px; word-break: break-word; flex: 1; }
  .vf-meta { font-size: 10px; color: #a5b4fc; margin-bottom: 2px; }
`);

const root = voodoo.mount(el("div", "vf-root"));
root.setAttribute("data-voodoo-mod", "discord-obsidian-fusion");
root.setAttribute("data-feed-count", "0");
root.setAttribute("data-head-rev", "");
root.setAttribute("data-last-beam", "");

const pill = el("div", "vf-pill");
const pillTitle = el("span", "", "Fusion · " + appName);
const pillCount = el("span", "vf-badge", "0");
pill.appendChild(pillTitle);
pill.appendChild(pillCount);

const deck = el("div", "vf-deck");
const noteBar = el("div", "vf-bar");
const noteIn = el("input");
noteIn.type = "text";
noteIn.placeholder = "Snippet or clip note (Ctrl+Shift+V)";
const beamBtn = el("button", "vf-btn", "Beam");
beamBtn.type = "button";
const pingBtn = el("button", "vf-btn", "Ping");
pingBtn.type = "button";
noteBar.appendChild(noteIn);
noteBar.appendChild(beamBtn);
noteBar.appendChild(pingBtn);

const feed = el("div", "vf-feed");

const stateBar = el("div", "vf-bar");
const saveBtn = el("button", "vf-btn", "Save Snapshot");
saveBtn.type = "button";
const revSelect = el("select");
const restoreBtn = el("button", "vf-btn", "Restore");
restoreBtn.type = "button";
stateBar.appendChild(saveBtn);
stateBar.appendChild(revSelect);
stateBar.appendChild(restoreBtn);

deck.appendChild(noteBar);
deck.appendChild(feed);
deck.appendChild(stateBar);
root.appendChild(pill);
root.appendChild(deck);

function renderFeed() {
  root.setAttribute("data-feed-count", String(items.length));
  pillCount.textContent = String(items.length);
  const children = [];
  for (const it of items) {
    const card = el("div", "vf-card");
    const body = el("div", "vf-card-txt");
    body.appendChild(el("div", "vf-meta", "[" + (it.from || "peer") + " · " + (it.time || "") + "]"));
    body.appendChild(el("div", "", it.text || ""));
    const cp = el("button", "vf-btn", "Copy");
    cp.type = "button";
    cp.addEventListener("click", function () {
      if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(it.text || "").catch(function () {});
    });
    card.appendChild(body);
    card.appendChild(cp);
    children.push(card);
  }
  feed.replaceChildren.apply(feed, children);
}

function addItem(it) {
  if (!it || !it.text) return;
  if (it.id && seenIds.has(it.id)) return;
  if (it.id) seenIds.add(it.id);
  items.unshift(it);
  if (items.length > 20) items.length = 20;
  root.setAttribute("data-last-beam", it.text);
  renderFeed();
}

function readClipText() {
  const typed = noteIn.value.trim();
  if (typed) return typed;
  const sel = window.getSelection ? String(window.getSelection()).trim() : "";
  if (sel) return sel;
  return "Clip from " + appName + ": " + (document.title || location.hostname || "workspace");
}

function emitBeam(kind, text) {
  const item = {
    id: appName + "-" + Date.now() + "-" + Math.random().toString(16).slice(2, 6),
    kind: kind,
    from: appName,
    text: text,
    time: new Date().toLocaleTimeString()
  };
  addItem(item);
  voodoo.bus.emit(kind === "ping" ? "fusion.ping" : "fusion.beam", item);
}

async function refreshRevs(selectRev) {
  try {
    const list = await voodoo.state.list(SLOT);
    const opts = [];
    for (let i = list.length - 1; i >= 0; i--) {
      const r = list[i];
      const o = el("option", "", r.rev + " (" + r.seq + ")");
      o.value = r.rev;
      opts.push(o);
    }
    revSelect.replaceChildren.apply(revSelect, opts);
    if (selectRev) revSelect.value = selectRev;
  } catch (_) {}
}

async function saveSnapshot() {
  const res = await voodoo.state.save(SLOT, { items: items, note: noteIn.value }, { count: items.length, app: appName });
  if (res && res.rev) {
    root.setAttribute("data-head-rev", res.rev);
    await refreshRevs(res.rev);
  }
}

async function restoreSnapshot(rev) {
  const snap = await voodoo.state.load(SLOT, rev ? { rev: rev, full: true } : { full: true });
  if (!snap || !snap.data) return;
  items = Array.isArray(snap.data.items) ? snap.data.items.slice(0, 20) : [];
  seenIds.clear();
  for (const it of items) if (it && it.id) seenIds.add(it.id);
  if (typeof snap.data.note === "string") noteIn.value = snap.data.note;
  if (snap.rev) root.setAttribute("data-head-rev", snap.rev);
  renderFeed();
}

voodoo.bus.on("fusion.*", function (data) {
  if (data && typeof data === "object") addItem(data);
});

pill.addEventListener("click", function () { open = !open; deck.classList.toggle("open", open); });
beamBtn.addEventListener("click", function () { emitBeam("beam", readClipText()); noteIn.value = ""; });
pingBtn.addEventListener("click", function () { emitBeam("ping", appName + " online @ " + (document.title || "ready")); });
saveBtn.addEventListener("click", function () { saveSnapshot(); });
restoreBtn.addEventListener("click", function () { restoreSnapshot(revSelect.value); });

voodoo.listen(window, "keydown", function (ev) {
  if (ev.ctrlKey && ev.shiftKey && ev.key.toLowerCase() === "v") {
    ev.preventDefault();
    open = !open;
    deck.classList.toggle("open", open);
    if (open) noteIn.focus();
  }
});

await restoreSnapshot("");
await refreshRevs(root.getAttribute("data-head-rev"));
