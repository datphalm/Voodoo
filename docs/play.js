"use strict";

// The sandbox only changes Sunskipper's in-memory model. Retain exactly
// three seconds of simulation time, independent of the screen refresh rate.
function createPlayback(game) {
  const hz = 120, ring = new Array(3 * hz + 1);
  const initial = game.snapshot();
  let head = 0, size = 1, fraction = 0, rewind = null, rewinds = 0;
  ring[0] = initial;

  function remember() {
    ring[head] = game.snapshot();
  }

  function reset() {
    rewind = null;
    rewinds = 0;
    game.hold(false);
    game.restore(initial);
    head = fraction = 0;
    size = 1;
    remember();
  }

  function begin() {
    if (rewind || size < 2) return;
    rewind = {left: size - 1, elapsed: 0, paused: game.snapshot().phase === "paused"};
    game.hold(true);
    fraction = 0;
  }

  function advance(dt, reduce) {
    if (rewind) {
      rewind.elapsed += Math.max(0, dt);
      const steps = reduce ? rewind.left : Math.min(rewind.left, Math.floor(rewind.elapsed * hz * 3));
      rewind.elapsed -= steps / (hz * 3);
      rewind.left -= steps;
      head = (head + ring.length - steps) % ring.length;
      size -= steps;
      game.restore(ring[head]);
      if (!rewind.left) {
        const paused = rewind.paused;
        game.hold(false);
        rewind = null;
        rewinds++;
        game.start();
        if (paused) game.pause();
        remember();
      }
      return;
    }
    if (game.snapshot().phase !== "running") return;
    fraction += Math.min(.125, Math.max(0, dt)) * hz;
    while (fraction >= 1) {
      fraction--;
      game.advance(1 / hz);
      head = (head + 1) % ring.length;
      size = Math.min(size + 1, ring.length);
      remember();
      if (ring[head].phase === "crashed") break;
    }
  }

  function act(action) {
    if (action === "reset") return reset();
    if (rewind) {
      if (action === "suspend") rewind.paused = true;
      return;
    }
    const state = game.snapshot();
    if (action === "rewind" || (action === "jump" && state.phase === "crashed")) return begin();
    if (action === "jump") game.jump();
    if (action === "pause" || (action === "suspend" && state.phase === "running")) game.pause();
    if (action === "gravity") game.command("gravity", state.gravity === 1 ? .4 : 1);
    if (action === "night") game.command("night");
    remember();
  }

  return {
    advance, act,
    get rewinds() { return rewinds; },
    get seconds() { return (size - 1) / hz; },
    get rewinding() { return rewind !== null; }
  };
}

// Only use the game canvas and visible run statistics. No screenshot, page URL
// or external image is needed, even when the playground is opened from disk.
function runCard(canvas, state, rewinds) {
  const card = document.createElement("canvas");
  card.width = 1200;
  card.height = 900;
  const ctx = card.getContext("2d", {alpha:false});
  const paper = "#f5f4ee", orange = "#ff8054", gray = "#c0c5c8";
  const mono = "Consolas, monospace";
  function text(value, x, y, font, color, align = "left", width = 1104) {
    ctx.font = font;
    ctx.fillStyle = color;
    ctx.textAlign = align;
    ctx.fillText(value, x, y, width);
  }
  ctx.fillStyle = "#101214";
  ctx.fillRect(0, 0, card.width, card.height);
  text("Voodoo", 48, 78, "bold 49px Arial, sans-serif", paper);
  text("/   Sunskipper", 248, 78, "italic 48px Georgia, serif", orange);
  text("BROWSER DEMO", 1152, 73, "bold 25px " + mono, gray, "right");
  ctx.save();
  ctx.beginPath();
  ctx.roundRect(48, 118, 1104, 518, 22);
  ctx.clip();
  ctx.drawImage(canvas, 48, 118, 1104, 518);
  ctx.restore();
  const meters = Math.floor(state.distance / 12);
  text(meters + " m", 44, 767, "bold 116px Arial, sans-serif", paper, "left", 610);
  text(rewinds + (rewinds === 1 ? " rewind" : " rewinds"), 1152, 714,
    "bold 42px Arial, sans-serif", orange, "right", 460);
  const mode = (state.night ? "Night" : "Day") + "  /  " + state.gravity + "× gravity";
  text(mode, 1152, 765, "29px " + mono, gray, "right");
  ctx.fillStyle = "#393c40";
  ctx.fillRect(48, 803, 1104, 2);
  text("Can you go further?", 48, 862, "bold 30px Arial, sans-serif", paper);
  text("github.com/datphalm/Voodoo", 1152, 862, "bold 28px " + mono, orange, "right");
  return card;
}

function playground() {
  const el = id => document.getElementById(id);
  const canvas = el("canyon"), launch = el("start-run");
  const game = createSunskipper(), playback = createPlayback(game);
  const reduce = matchMedia("(prefers-reduced-motion: reduce)");
  const draw = sunskipperScene(game, canvas, render);
  let last = null, request = null;

  function step(now) {
    request = null;
    if (last !== null) playback.advance((now - last) / 1000, reduce.matches);
    last = now;
    render();
  }

  // Avoid writing the live region on every frame.
  function label(node, value) {
    if (node.textContent !== value) node.textContent = value;
  }
  function render() {
    const state = game.snapshot();
    const busy = playback.rewinding;
    const running = state.phase === "running";
    const paused = state.phase === "paused";
    const crashed = state.phase === "crashed";
    draw(state);
    const caption = crashed ? "Rewind" : paused ? "Resume" : "Play demo";
    launch.hidden = busy || running;
    label(launch.querySelector("span"), caption);
    launch.setAttribute("aria-label", caption + " · Sunskipper");
    el("rewinding").hidden = !busy;
    el("rewind").disabled = busy || !playback.seconds;
    el("pause").disabled = busy || !(running || paused);
    el("save-run").hidden = busy || !(crashed || paused);
    label(el("pause"), paused ? "Resume" : "Pause");
    for (const option of ["night", "gravity"]) {
      const on = option === "night" ? state.night : state.gravity !== 1;
      el(option).setAttribute("aria-pressed", String(on));
      el(option).disabled = busy;
    }
    label(el("duration"), playback.seconds && playback.seconds < 3 ? playback.seconds.toFixed(1) + "s" : "3s");
    label(el("meters"), String(Math.floor(state.distance / 12)).padStart(4,"0") + " m");
    label(el("play-hint"), busy ? "Rewinding…" : crashed ? "Crashed! Rewind and jump before the cactus." :
      paused ? "Paused. Tap the scene or press P to resume." :
      running ? "Tap or press Space to jump. Press R to rewind." :
      "Tap or press Space to jump. Try rewind after a crash.");
    if ((busy || running) && !document.hidden) {
      if (request === null) request = requestAnimationFrame(step);
    } else {
      if (request !== null) cancelAnimationFrame(request);
      last = request = null;
    }
  }

  function act(action) {
    playback.act(action);
    if (action === "jump" || action === "rewind") canvas.focus({preventScroll:true});
    render();
  }
  for (const id of ["gravity", "night", "pause", "rewind", "reset"]) {
    el(id).onclick = event => {
      act(id);
      // A pointer click on a toggle should not steal the next Space jump.
      // Keep focus on controls activated by keyboard for normal Tab navigation.
      if (event.detail && game.snapshot().phase === "running") canvas.focus({preventScroll:true});
    };
  }
  el("save-run").onclick = () => {
    const state = game.snapshot();
    const card = runCard(canvas, state, playback.rewinds);
    card.toBlob(blob => {
      if (!blob) {
        label(el("play-hint"), "Unable to save this card. Please try again.");
        return;
      }
      const link = document.createElement("a");
      link.download = "sunskipper-" + Math.floor(state.distance / 12) + "m.png";
      link.href = URL.createObjectURL(blob);
      link.click();
      setTimeout(() => URL.revokeObjectURL(link.href), 30000);
    }, "image/png");
  };
  canvas.onclick = launch.onclick = () => act("jump");
  canvas.onkeydown = event => {
    if (event.ctrlKey || event.metaKey || event.altKey) return;
    const action = {Space:"jump", ArrowUp:"jump", Enter:"jump", KeyP:"pause", KeyR:"rewind"}[event.code];
    if (!action) return;
    event.preventDefault();
    if (!event.repeat) act(action);
  };
  document.addEventListener("visibilitychange", () => {
    if (document.hidden) playback.act("suspend");
    render();
  });
  new IntersectionObserver(([entry]) => {
    if (!entry.isIntersecting) act("suspend");
  }).observe(canvas);
  render();
}

if (typeof module !== "undefined") module.exports = {createPlayback};
else playground();
