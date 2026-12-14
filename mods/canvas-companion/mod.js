const home = voodoo.mount(document.createElement("button"));
const canvas = document.createElement("canvas");
const bubble = document.createElement("span");
const ctx = canvas.getContext("2d");
if (!ctx) throw Error("Canvas Companion requires a 2D canvas context.");
home.type = "button";
home.dataset.voodooMod = "canvas-companion";
home.setAttribute("aria-label", "Toggle Pip’s speech bubble");
home.setAttribute("aria-expanded", "false");
canvas.setAttribute("aria-hidden", "true");
bubble.hidden = true;
home.append(canvas, bubble);
voodoo.style(`
  button[data-voodoo-mod="canvas-companion"] {
    all:initial; position:fixed; z-index:2147483646; bottom:14px; right:14px; width:112px; height:112px;
    display:block; cursor:pointer; border-radius:50%; -webkit-app-region:no-drag; touch-action:manipulation;
  }
  button[data-voodoo-mod="canvas-companion"]:focus-visible { outline:2px solid #46c7bb; outline-offset:2px }
  button[data-voodoo-mod="canvas-companion"] canvas { display:block; width:112px; height:112px; pointer-events:none }
  button[data-voodoo-mod="canvas-companion"] span:not([hidden]) {
    position:absolute; right:16px; bottom:105px; display:block; pointer-events:none; white-space:nowrap;
    background:#132a43; color:#f7fffd; border:1px solid #a4ebd5; border-radius:16px 16px 3px 16px;
    font:600 12px/1.35 system-ui,sans-serif; padding:8px 13px; box-shadow:0 4px 16px #12274130;
  }
`);

const ink = "#163451", mint = "#a3f8d7", gold = "#ffe799";
const shell = ctx.createLinearGradient(0, -26, 0, 28);
shell.addColorStop(0, "#dcfff2");
shell.addColorStop(.45, mint);
shell.addColorStop(1, "#52beb5");
const sides = [-1, 1];
const motion = window.matchMedia?.("(prefers-reduced-motion: reduce)");
const slot = "canvas-companion";
let gazeX = 0, gazeY = 0, aimX = 0, aimY = 0, bounce = 0, energy = 0;
let lastKey = 0, lastFrame = 0, pulse = 0, raf = null, changed = false, room;
function stop() {
  if (raf !== null) cancelAnimationFrame(raf);
  raf = null;
}
function resize() {
  stop();
  if (document.hidden || voodoo.signal.aborted) return;
  const scale = Math.min(3, Math.max(2, window.devicePixelRatio || 1));
  canvas.width = canvas.height = Math.round(scale * 112);
  ctx.setTransform(canvas.width / 112, 0, 0, canvas.height / 112, 0, 0);
  ctx.lineCap = ctx.lineJoin = "round";
  frame(performance.now(), true);
}
function paint(fill, stroke, width = 2.4) {
  if (fill) { ctx.fillStyle = fill; ctx.fill(); }
  if (stroke) { ctx.strokeStyle = stroke; ctx.lineWidth = width; ctx.stroke(); }
}
function oval(x, y, rx, ry, fill, stroke, angle = 0) {
  ctx.beginPath();
  ctx.ellipse(x, y, rx, ry, angle, 0, Math.PI * 2);
  paint(fill, stroke);
}
function star(x, y, size) {
  ctx.beginPath();
  for (let i = 0; i < 8; i++) {
    const angle = i * Math.PI / 4, r = i % 2 ? size * .34 : size;
    ctx.lineTo(x + Math.cos(angle) * r, y + Math.sin(angle) * r * 1.25);
  }
  ctx.closePath();
  paint(gold, ink, 1.3);
}

function frame(now, force = false) {
  raf = null;
  if (document.hidden || voodoo.signal.aborted) return;
  if (!home.isConnected) document.body?.append(home);
  const still = motion?.matches;
  if (!force && !still && now - lastFrame < 30) return request();
  const dt = Math.min(64, now - lastFrame);
  lastFrame = now;
  const t = still ? 0 : now / 1000;
  const ease = still ? 1 : 1 - Math.exp(-dt / 90);
  gazeX += (aimX - gazeX) * ease;
  gazeY += (aimY - gazeY) * ease;
  energy *= Math.exp(-dt / 430);
  bounce += (energy - bounce) * ease;
  const flash = still ? 0 : Math.max(0, 1 - (now - pulse) / 1200);
  const bob = still ? 0 : Math.sin(t * 2.7) * 3 - 5 * bounce + Math.sin(t * 16) * bounce;
  const blink = still ? 1 : Math.min(1, Math.abs((t + 1.7) % 4.6 - 2.3) * 12);
  ctx.clearRect(0, 0, 112, 112);
  oval(56, 99, 23 + bob * .9, 3.2, "#10244532");
  ctx.save();
  ctx.translate(56, 57 + bob);
  ctx.rotate(gazeX * .08 + .025 * Math.sin(t * 3));
  const flap = Math.sin(t * 5) * .14 + bounce * .55;
  for (const sign of sides) {
    oval(sign * 32, 7, 14, 6, "#63cdbf", ink, -sign * (.55 + flap));
    oval(sign * 15, 25, 8, 6, "#50b0ae", ink, sign * .2);
  }
  const tip = Math.sin(t * 2.7) * 3 + gazeX * 3;
  ctx.beginPath();
  ctx.moveTo(0, -24);
  ctx.quadraticCurveTo(-4, -34, tip, -38);
  paint(null, ink);
  oval(tip, -39, 5.2, 5.2, flash ? gold : "#ff957e", ink);
  oval(tip - 1.3, -40.4, 1.6, 1.4, "white");
  oval(0, 0, 34, 28, shell, ink);
  oval(-14, -20, 6.5, 1.8, "#ffffffcc", null, -.36);
  ctx.translate(gazeX * 3, gazeY * 3);
  oval(0, 2, 26, 18.5, "#142d4a", ink);
  oval(0, 0, 23.7, 15, "#203f5f");
  for (const sign of sides) {
    const x = sign * 10 + gazeX * 3, y = 1 + gazeY * 3;
    oval(x, y, 3.5, .6 + 5 * blink, flash ? gold : "#beffea");
    if (blink > .65) oval(x - .7, y - 2, 1.3, 1.6, "white");
    oval(sign * 17, 8, 3, 1.5, "#ffada3");
  }
  ctx.beginPath();
  ctx.moveTo(-3, 7);
  ctx.quadraticCurveTo(0, 10 + bounce * 3, 3, 7);
  paint(null, mint, 1.6);
  ctx.restore();
  if (flash) {
    star(16, 34 - 12 * (1 - flash), 6 * flash);
    star(94, 20 + flash * 6, 4.5 * flash);
    star(91, 87 - 4 * flash, 3.5 * flash);
  }
  if (!still) request();
}
function request() {
  if (raf === null && !document.hidden && !voodoo.signal.aborted) raf = requestAnimationFrame(frame);
}
function react(message) {
  bubble.textContent = message;
  pulse = performance.now();
  energy = 1;
  request();
}
function show(visible) {
  bubble.hidden = !visible;
  home.setAttribute("aria-expanded", String(visible));
  if (visible) react("Hi, I’m Pip!");
}
voodoo.listen(window, "pointermove", e => {
  aimX = Math.tanh((e.clientX - innerWidth + 70) / 170);
  aimY = Math.tanh((e.clientY - innerHeight + 70) / 170);
  request();
}, { passive: true });
voodoo.listen(window, "keydown", e => {
  if (e.repeat || e.ctrlKey || e.metaKey || e.altKey || e.target?.type === "password") return;
  const now = performance.now();
  const gap = now - lastKey;
  lastKey = now;
  energy = Math.min(1, energy + (gap < 240 ? .45 : .2));
  if (gap < 240 && energy > .85 && !bubble.hidden) bubble.textContent = "You’re on a roll!";
  request();
}, true);
voodoo.listen(home, "click", () => {
  changed = true;
  show(bubble.hidden);
  if (!bubble.hidden) room?.send({ wave: true });
  voodoo.state.save(slot, { open: !bubble.hidden }).catch(() => {});
});
voodoo.listen(window, "resize", resize);
voodoo.listen(document, "visibilitychange", resize);
voodoo.listen(window, "popstate", request);
if (motion) voodoo.listen(motion, "change", request);
voodoo.onCleanup(stop);
resize();

voodoo.state.load(slot).then(state => {
  if (!changed && !voodoo.signal.aborted && state?.open === true) show(true);
}).catch(() => {});
try {
  room = voodoo.room(slot);
  voodoo.onCleanup(room.on("join", () => react("A friend arrived!")));
  voodoo.onCleanup(room.on("message", () => react("Someone waved!")));
  voodoo.onCleanup(voodoo.bus.on("companion.*", () => react("A little ping!")));
  voodoo.onCleanup(voodoo.bus.on("fusion.ping", () => react("A little ping!")));
} catch { /* Browser scopes may omit shared rooms and bus topics. */ }
