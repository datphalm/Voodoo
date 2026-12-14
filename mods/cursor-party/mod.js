const PALETTE = ["#ff6b6b", "#4ecdc4", "#ffd166", "#a78bfa", "#38bdf8", "#f472b6"];
const REACTS = ["\u26a1", "\ud83d\udd25", "\u2728", "\ud83d\udc40"];
const myColor = PALETTE[Math.floor(Math.random() * PALETTE.length)];
const appLabel = voodoo.app || "app";
function el(tag, cls, text) {
  const n = document.createElement(tag);
  if (cls) n.className = cls;
  if (text !== undefined) n.textContent = String(text);
  return n;
}
voodoo.style(`
  .vp-overlay { position: fixed; inset: 0; pointer-events: none; z-index: 2147483645; overflow: hidden; }
  .vp-cursor { position: fixed; top: 0; left: 0; will-change: transform; pointer-events: none; display: flex; align-items: flex-start; gap: 4px; }
  .vp-tag { font: 600 11px/1.2 system-ui, sans-serif; color: #0f1117; padding: 2px 7px; border-radius: 999px; box-shadow: 0 2px 8px rgba(0,0,0,.35); white-space: nowrap; }
  .vp-burst { position: fixed; font-size: 22px; pointer-events: none; transition: transform 850ms cubic-bezier(.16,1,.3,1), opacity 850ms ease; }
  .vp-hud { position: fixed; right: 16px; bottom: 16px; z-index: 2147483646; font: 12px/1.35 system-ui, sans-serif; color: #eef2ff; background: rgba(17,20,29,.92); border: 1px solid rgba(255,255,255,.14); border-radius: 12px; padding: 8px 10px; box-shadow: 0 10px 28px rgba(0,0,0,.45); min-width: 210px; max-width: 290px; }
  .vp-row { display: flex; align-items: center; justify-content: space-between; gap: 6px; }
  .vp-dot { width: 8px; height: 8px; border-radius: 50%; display: inline-block; margin-right: 6px; }
  .vp-btn { cursor: pointer; border: 1px solid rgba(255,255,255,.15); background: rgba(255,255,255,.07); color: #eef2ff; border-radius: 7px; padding: 2px 6px; font-size: 12px; }
  .vp-btn:hover { background: rgba(255,255,255,.18); }
  .vp-chat { margin-top: 6px; display: none; gap: 5px; }
  .vp-chat.open { display: flex; }
  .vp-chat input { flex: 1; min-width: 0; border: 1px solid rgba(255,255,255,.18); background: rgba(0,0,0,.35); color: #fff; border-radius: 7px; padding: 4px 7px; font-size: 12px; outline: none; }
  .vp-msgs { margin-top: 6px; display: flex; flex-direction: column; gap: 3px; max-height: 84px; overflow: hidden; }
  .vp-msg { font-size: 11px; color: #dbeafe; background: rgba(255,255,255,.06); border-radius: 6px; padding: 3px 6px; word-break: break-word; }
`);
const overlay = voodoo.mount(el("div", "vp-overlay"));
const hud = voodoo.mount(el("div", "vp-hud"));
hud.setAttribute("data-voodoo-mod", "cursor-party");
hud.setAttribute("data-peer-count", "1");
hud.setAttribute("data-remote-cursors", "0");
hud.setAttribute("data-last-chat", "");
const topRow = el("div", "vp-row");
const titleWrap = el("div");
const dot = el("span", "vp-dot");
dot.style.background = myColor;
const titleTxt = el("span", "", appLabel + " · 1 peer");
titleWrap.append(dot, titleTxt);
const btnWrap = el("div", "vp-row");
REACTS.forEach(function (emoji, idx) {
  const b = el("button", "vp-btn", emoji);
  b.type = "button";
  b.title = "React (Alt+" + (idx + 1) + ")";
  b.addEventListener("click", function () { sendReact(emoji); });
  btnWrap.appendChild(b);
});
const chatToggle = el("button", "vp-btn", "Chat");
chatToggle.type = "button";
chatToggle.title = "Toggle mini-chat (Alt+C)";
btnWrap.appendChild(chatToggle);
topRow.append(titleWrap, btnWrap);
const msgsBox = el("div", "vp-msgs");
const chatRow = el("form", "vp-chat");
const chatInput = el("input");
chatInput.type = "text";
chatInput.maxLength = 280;
chatInput.placeholder = "Say hi to peers... (Enter)";
const sendBtn = el("button", "vp-btn", "Send");
sendBtn.type = "submit";
chatRow.append(chatInput, sendBtn);
hud.append(topRow, msgsBox, chatRow);
const room = voodoo.room("party", { name: appLabel, meta: { app: appLabel, color: myColor } });
const cursors = new Map(), bursts = new Map();
function labelFor(value) {
  return typeof value === "string" && value ? value.slice(0, 28) : "peer";
}
let lastNorm = { x: 0.5, y: 0.5 };

function createCursorNode(color, label) {
  const wrap = el("div", "vp-cursor");
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("width", "18");
  svg.setAttribute("height", "18");
  svg.setAttribute("viewBox", "0 0 24 24");
  const path = document.createElementNS("http://www.w3.org/2000/svg", "path");
  path.setAttribute("d", "M4 3l16 8.5-7 2-3.5 7L4 3z");
  path.setAttribute("fill", color);
  path.setAttribute("stroke", "#0f1117");
  path.setAttribute("stroke-width", "1.6");
  svg.appendChild(path);
  const tag = el("span", "vp-tag", label);
  tag.style.background = color;
  wrap.append(svg, tag);
  overlay.appendChild(wrap);
  return wrap;
}

function spawnBurst(nx, ny, emoji) {
  if (!REACTS.includes(emoji) || !Number.isFinite(nx) || !Number.isFinite(ny) ||
      nx < 0 || nx > 1 || ny < 0 || ny > 1 || bursts.size >= 32) return;
  const node = el("div", "vp-burst", emoji);
  node.style.left = Math.round(nx * Math.max(window.innerWidth || 800, 1)) + "px";
  node.style.top = Math.round(ny * Math.max(window.innerHeight || 600, 1)) + "px";
  node.style.opacity = "1";
  overlay.appendChild(node);
  const frame = requestAnimationFrame(function () {
    node.style.transform = "translate3d(" + Math.round((Math.random() - 0.5) * 32) + "px, -54px, 0) scale(1.35)";
    node.style.opacity = "0";
  });
  const timer = setTimeout(function () { node.remove(); bursts.delete(node); }, 900);
  bursts.set(node, {frame, timer});
}

function pushChat(who, text) {
  const clean = typeof text === "string" ? text.trim().slice(0, 280) : "";
  if (!clean) return;
  hud.setAttribute("data-last-chat", clean);
  msgsBox.appendChild(el("div", "vp-msg", who + ": " + clean));
  while (msgsBox.children.length > 4) msgsBox.firstChild.remove();
}

function sendReact(emoji) {
  spawnBurst(lastNorm.x, lastNorm.y, emoji);
  room.send({ x: lastNorm.x, y: lastNorm.y, emoji: emoji }, { event: "react" });
}

function syncCounts() {
  const n = Math.max(1, room.peers().length);
  titleTxt.textContent = appLabel + " · " + n + (n === 1 ? " peer" : " peers");
  hud.setAttribute("data-peer-count", String(n));
  hud.setAttribute("data-remote-cursors", String(cursors.size));
}

room.on("peers", function (peers) {
  const alive = new Set(peers.map(function (p) { return p.id; }));
  for (const [id, st] of cursors.entries()) {
    if (!alive.has(id)) { st.el.remove(); cursors.delete(id); }
  }
  syncCounts();
});
room.on("cursor", function (data, msg) {
  if (!Number.isFinite(data?.x) || !Number.isFinite(data?.y) ||
      !msg?.from || msg.from === room.self?.id) return;
  const x = Math.max(0, Math.min(1, data.x));
  const y = Math.max(0, Math.min(1, data.y));
  let st = cursors.get(msg.from);
  if (!st) {
    if (cursors.size >= 32) return;
    const color = PALETTE.includes(data.color) ? data.color : "#38bdf8";
    st = { el: createCursorNode(color, labelFor(data.app) + " · " + String(msg.from).slice(-4)), tx: x, ty: y, cx: x, cy: y };
    cursors.set(msg.from, st);
    syncCounts();
  }
  st.tx = x;
  st.ty = y;
});
room.on("react", function (d) { if (d) spawnBurst(d.x, d.y, d.emoji); });
room.on("chat", function (d, m) { if (d) pushChat(labelFor(d.app || m?.from), d.text); });

let lastSent = 0;
voodoo.listen(window, "pointermove", function (ev) {
  lastNorm = { x: Math.max(0, Math.min(1, ev.clientX / Math.max(window.innerWidth || 1, 1))), y: Math.max(0, Math.min(1, ev.clientY / Math.max(window.innerHeight || 1, 1))) };
  const now = performance.now();
  if (now - lastSent < 16) return;
  lastSent = now;
  room.send({ x: lastNorm.x, y: lastNorm.y, color: myColor, app: appLabel }, { event: "cursor" });
}, { passive: true });

chatToggle.addEventListener("click", function () {
  chatRow.classList.toggle("open");
  if (chatRow.classList.contains("open")) chatInput.focus();
});
chatRow.addEventListener("submit", function (ev) {
  ev.preventDefault();
  const txt = chatInput.value.trim();
  if (!txt) return;
  chatInput.value = "";
  pushChat("me", txt);
  room.send({ app: appLabel, text: txt }, { event: "chat" });
});
voodoo.listen(window, "keydown", function (ev) {
  if (!ev.altKey) return;
  const k = ev.key.toLowerCase();
  if (k === "c") { ev.preventDefault(); chatToggle.click(); return; }
  const idx = Number(k) - 1;
  if (idx >= 0 && idx < REACTS.length) { ev.preventDefault(); sendReact(REACTS[idx]); }
});

let rafId = 0;
function tick() {
  const vw = Math.max(window.innerWidth || 800, 1);
  const vh = Math.max(window.innerHeight || 600, 1);
  for (const st of cursors.values()) {
    st.cx += (st.tx - st.cx) * 0.34;
    st.cy += (st.ty - st.cy) * 0.34;
    st.el.style.transform = "translate3d(" + Math.round(st.cx * vw) + "px," + Math.round(st.cy * vh) + "px,0)";
  }
  rafId = requestAnimationFrame(tick);
}
rafId = requestAnimationFrame(tick);
voodoo.onCleanup(function () {
  cancelAnimationFrame(rafId);
  for (const {frame, timer} of bursts.values()) {
    cancelAnimationFrame(frame);
    clearTimeout(timer);
  }
  bursts.clear();
  cursors.clear();
});
