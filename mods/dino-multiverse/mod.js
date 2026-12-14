if ("__voodooRun" in window) throw Error("This tab already has a timeline.");
const fixture = (location.protocol === "file:" || ["localhost", "127.0.0.1", "[::1]"].includes(location.hostname)) && window.sunskipper;
const native = !fixture && (window.__voodooDinoHost || location.href === "chrome://dino/" &&
  (window.Runner?.instance_ || window.Runner?.getInstance?.()));
if (!fixture && !(native?.horizon && native.tRex)) throw Error("Choose the Sunskipper fixture or an attached Chrome Dino game.");

function chromeGame(r) {
  const hero = r.tRex, horizon = r.horizon, root = document.documentElement;
  const speedKey = "speed" in r.config ? "speed" : "SPEED", gravityKey = "gravity" in hero.config ? "gravity" : "GRAVITY";
  const speed = r.config[speedKey], gravity = hero.config[gravityKey], models = new Map();
  function fields(o, keys) {
    const result = {};
    for (const k of keys) if (typeof o[k] === "boolean" || typeof o[k] === "string" || Number.isFinite(o[k])) result[k] = o[k] === 0 ? 0 : o[k];
    return result;
  }
  const obstacleFields = ["xPos", "yPos", "currentFrame", "timer", "remove", "followingObstacleCreated", "gap", "speedOffset"];
  const motion = ["xPos", "yPos", "jumpVelocity", "jumping", "ducking", "speedDrop", "reachedMinHeight", "status", "currentFrame", "timer"];
  const pace = ["distanceRan", "currentSpeed", "runningTime", "activated", "playingIntro", "inverted", "invertTimer"];
  function obstacle(o) {
    const kind = [o.typeConfig.type, o.width, o.size].join("/");
    // Keep native drawing assets off the serializable timeline.
    if (!models.has(kind)) models.set(kind, o);
    return {kind, state: fields(o, obstacleFields)};
  }
  function snapshot() {
    return {
      phase: r.crashed ? "crashed" : r.playing ? "running" : r.paused ? "paused" : "ready",
      runner: fields(r, pace), hero: fields(hero, motion), obstacles: horizon.obstacles.map(obstacle),
      history: [...(horizon.obstacleHistory || [])], night: root.classList.contains("inverted"),
      speed: r.config[speedKey], gravity: hero.config[gravityKey]
    };
  }
  function restore(s) {
    if (!s?.runner || !s.hero || !Array.isArray(s.obstacles) || !Array.isArray(s.history) || !Number.isFinite(s.speed) || !Number.isFinite(s.gravity) || s.obstacles.some(o => !o?.state || !models.has(o.kind))) return false;
    Object.assign(r, fields(s.runner, pace)); Object.assign(hero, fields(s.hero, motion));
    r.config[speedKey] = s.speed; hero.config[gravityKey] = s.gravity; root.classList.toggle("inverted", s.night);
    horizon.obstacleHistory = [...s.history];
    horizon.obstacles = s.obstacles.map(({kind,state}) => { const model = models.get(kind); return Object.assign(Object.create(Object.getPrototypeOf(model)), model, fields(state, obstacleFields)); });
    r.crashed = s.phase === "crashed"; r.containerEl?.classList.toggle("crashed", r.crashed);
    r.clearCanvas(); horizon.update(0, 0, false, s.night); for (const o of horizon.obstacles) o.draw();
    hero.update(0, s.hero.status); r.distanceMeter.update(0, Math.ceil(s.runner.distanceRan)); return true;
  }
  function hold(frozen, s) {
    if (frozen) { r.stop(); r.gameOverPanel?.reset(); r.updatePending = false; return; }
    r.paused = s.phase === "paused";
    if (s.phase === "running") { r.play(); Object.assign(hero, fields(s.hero, motion)); }
    else if (s.phase === "ready") r.update();
    else if (s.phase === "crashed") r.gameOverPanel?.draw(r.altGameModeActive, hero);
  }
  function command(op, n) {
    if (op === "night") { r.inverted = root.classList.toggle("inverted"); r.invertTimer = 0; }
    if (op === "speed") r.currentSpeed = r.config[speedKey] = speed * n;
    if (op === "gravity") hero.config[gravityKey] = gravity * n;
    if (op !== "bird") return true;
    const types = horizon.obstacleTypes, bird = types?.find(o => /pterodactyl/i.test(o.type));
    if (!r.playing || !bird || !horizon.addNewObstacle) return false;
    const count = horizon.obstacles.length;
    try {
      horizon.obstacleTypes = [bird];
      horizon.addNewObstacle(Math.max(r.currentSpeed, bird.minSpeed || 0));
    } finally { horizon.obstacleTypes = types; }
    return horizon.obstacles.length > count;
  }
  // Keep chrome://dino/ running when focusing another window (e.g. Notepad); restored on cleanup.
  voodoo.listen(window, "blur", e => {
    if (e.target === window && r.playing && !r.crashed) e.stopImmediatePropagation();
  }, true);
  return {snapshot, restore, hold, command};
}
const game = fixture || chromeGame(native), baseline = game.snapshot();
const el = tag => document.createElement(tag);
const hud = voodoo.mount(el("aside"), fixture ? document.querySelector(".stage") : document.body);
hud.dataset.voodooMod = "dino-multiverse";
hud.setAttribute("aria-label", "Voodoo rewind controls");
const rewind = el("button"), label = el("strong"), time = el("span"), key = el("kbd"), track = el("i"), fill = el("b"), toast = el("div");
rewind.type = "button"; rewind.title = "Rewind the last three seconds (R)";
label.textContent = "REWIND"; key.textContent = "R"; toast.setAttribute("role", "status");
track.append(fill); rewind.append(label, time, key, track); hud.append(rewind, toast);
voodoo.style(`
  [data-voodoo-mod=dino-multiverse] {
    position:${fixture ? "absolute" : "fixed"}; z-index:2147483646; inset:${fixture ? "5% 3% auto auto" : "22px 22px auto auto"};
    display:grid; justify-items:end; gap:10px; font:600 clamp(11px,1vw,16px)/1.2 "Segoe UI",sans-serif; color:#fef4e6; text-align:left; pointer-events:none; font-variant-numeric:tabular-nums;
  }
  [data-voodoo-mod=dino-multiverse] button { all:unset; cursor:pointer; pointer-events:auto; display:grid; align-items:center; grid-template-columns:auto 5em 1.8em; gap:.65em 1em; padding:.85em 1em .8em; border:1px solid #b6f7ea73; border-radius:1em; background:#1a1b37ed; box-shadow:0 6px 26px #3b26452b; color:#fff7ec; font:inherit; }
  [data-voodoo-mod=dino-multiverse] button:focus-visible { outline:3px solid #ffda84 }
  [data-voodoo-mod=dino-multiverse] strong { letter-spacing:.1em; font-size:.87em }
  [data-voodoo-mod=dino-multiverse] span { font:700 1.2em/1 Consolas,monospace; color:#8aefd3; text-align:right }
  [data-voodoo-mod=dino-multiverse] kbd { background:#39354f; border:1px solid #716584; border-radius:.4em; text-align:center; padding:.25em; font:inherit; color:#fff5e5; }
  [data-voodoo-mod=dino-multiverse] i { grid-column:1/-1; display:block; height:.27em; border-radius:1em; background:#57516b; overflow:hidden; }
  [data-voodoo-mod=dino-multiverse] b { display:block; width:100%; height:100%; background:#8aefd3; transform-origin:left; }
  [data-voodoo-mod=dino-multiverse] div { border-radius:1em; padding:.5em 1em; background:#1a1b37e8; font:inherit; color:#fff5e5; }
  [data-voodoo-mod=dino-multiverse] div:empty { display:none }
  [data-voodoo-mod=dino-multiverse][data-phase=crashed] button { border-color:#ffd48e }
  [data-voodoo-mod=dino-multiverse][data-phase=crashed] b { background:#ffd48e }
  [data-voodoo-mod=dino-multiverse][data-phase=rewinding] button { background:#273e57 }
  @media(max-width:650px) {     [data-voodoo-mod=dino-multiverse] button { grid-template-columns:auto 1.8em; padding:.6em; gap:.45em; }
    [data-voodoo-mod=dino-multiverse] strong { display:none } }
`);

const capacity = 256, frames = new Array(capacity);
let head = 0, size = 0, raf, replay, resume = 0, stamp = 0, lastFrame = performance.now(), noticeUntil = 0;
let current = window.__voodooRun = baseline;
voodoo.onCleanup(() => {
  cancelAnimationFrame(raf);
  try { game.hold(true); game.restore(baseline); }
  finally {
    delete window.__voodooRun;
    if (native && window.__voodooDinoHost === native) delete window.__voodooDinoHost;
    game.hold(false,baseline);
  }
});
function notice(message) { toast.textContent = message; noticeUntil = performance.now() + 1650; }
function capture(s, stamp) {
  head = (head + 1) % capacity;
  frames[head] = {stamp, state:s};
  size = Math.min(capacity, size + 1);
}
function back(n) { return frames[(head + capacity - n) % capacity]; }
function available() { return size ? Math.min(3000, stamp - back(size-1).stamp) : 0; }
function restore(s) {
  if (game.restore(s)) current = s; else notice("Incompatible branch");
  window.__voodooRun = current;
}
function command(text) {
  if (typeof text !== "string" || replay) return;
  const cmd = text.toLowerCase().trim();
  if (cmd === "rewind") {
    const duration = available();
    if (duration < 100) { notice("Start a run first"); return; }
    game.hold(true);
    replay = {start:performance.now(), duration, index:0};
    notice("Turning back " + (duration/1000).toFixed(2) + " s");
  } else {
    const match = /^(speed|gravity) (\d+(?:\.\d+)?)(x?)$/.exec(cmd);
    const op = match?.[1] || cmd, n = Number(match?.[2]);
    if (!["night","bird"].includes(op) &&
        !(op === "speed" && match?.[3] === "x" && n >= .25 && n <= 4) &&
        !(op === "gravity" && !match?.[3] && n >= .2 && n <= 2)) return;
    if (!game.command(op,n)) { notice("Start a run first"); return; }
    current = window.__voodooRun = game.snapshot();
    notice(({night:current.night ? "Night flight" : "Daylight", bird:"Bird incoming", speed:"Speed  ×" + n, gravity:"Gravity  ×" + n})[op]);
  }
  hud.dataset.command = cmd;
}
function frame(now) {
  if (voodoo.signal?.aborted) return;
  if (hud.isConnected === false) (fixture ? document.querySelector(".stage") : document.body)?.append(hud);
  const dt = Math.max(0, Math.min(125, now - lastFrame)); lastFrame = now;
  if (window.__voodooRun !== current && window.__voodooRun) {
    game.hold(true); replay = null;
    notice("Branch restored"); restore(window.__voodooRun);
    resume = now + 220; stamp = size = 0;
  }
  if (now < resume) { raf = requestAnimationFrame(frame); return; }
  if (resume) { resume = 0; game.hold(false,current); }
  let elapsed;
  if (replay) {
    const p = Math.max(0, Math.min(1, (now - replay.start)/870));
    const delta = replay.duration * p * p * (3 - 2 * p);
    while (replay.index < size - 1 && back(replay.index).stamp > stamp-delta) replay.index++;
    const saved = back(replay.index);
    restore(saved.state);
    elapsed = replay.duration - delta;
    if (p === 1) {
      size -= replay.index;
      head = (head + capacity - replay.index) % capacity;
      stamp = saved.stamp; replay = null;
      game.hold(false,current);
      notice("Back on track");
    }
  } else {
    const s = game.snapshot();
    if (s.phase === "running") {
      if (current.phase === "crashed" || current.phase === "ready") size = stamp = 0;
      stamp += dt;
      if (!size || stamp - back(0).stamp >= 13) capture(s,stamp);
    }
    current = window.__voodooRun = s;
    elapsed = available();
  }
  const seconds = (elapsed/1000).toFixed(2), phase = replay ? "rewinding" : current.phase;
  if (hud.dataset.phase !== phase) hud.dataset.phase = phase;
  if (hud.dataset.seconds !== seconds) {
    hud.dataset.seconds = seconds;
    time.textContent = seconds + " s";
    fill.style.transform = "scaleX(" + Math.max(0,elapsed/3000) + ")";
  }
  if (noticeUntil && now >= noticeUntil) { noticeUntil = 0; toast.textContent = ""; }
  raf = requestAnimationFrame(frame);
}
voodoo.listen(rewind,"click",() => command("rewind"));
voodoo.listen(window,"keydown",e => {
  if (e.code !== "KeyR" || e.ctrlKey || e.metaKey || e.altKey || e.repeat || e.isComposing || e.defaultPrevented) return;
  const target = e.composedPath?.()[0] ?? e.target;
  if (target?.isContentEditable || target?.closest?.("input,textarea,select,[role=textbox]")) return;
  e.preventDefault(); command("rewind");
});
try { voodoo.onCleanup(voodoo.bus.on("runner.command",command)); }
catch { notice("Local controls only"); }
raf = requestAnimationFrame(frame);
