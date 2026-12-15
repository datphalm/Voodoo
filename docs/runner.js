// Generated from the Sunskipper fixture by node site/refresh.js.
"use strict";

function createSunskipper() {
  const initial = () => ({phase: "ready", tick: 0, distance: 0, y: 0, vy: 0, speed: 1, gravity: 1, night: false, bird: -1});
  let s = initial(), carry = 0, frozen = false;
  const step = 1 / 120;
  const plantX = i => 1580 + 690 * i + 72 * Math.sin(2.8 * i);
  const nextPlant = x => Math.max(0, Math.floor((x - 1580) / 690));
  function start() {
    if (frozen) return;
    if (s.phase === "crashed") s = {...initial(), speed: s.speed, gravity: s.gravity, night: s.night};
    if (s.phase !== "running") s.phase = "running";
  }
  function jump() {
    if (frozen) return;
    if (s.phase !== "running") { start(); return; }
    if (!s.y) s.vy = 701;
  }
  function pause() {
    if (!frozen && (s.phase === "running" || s.phase === "paused")) s.phase = s.phase === "running" ? "paused" : "running";
  }
  function advance(seconds) {
    if (frozen || s.phase !== "running" || !Number.isFinite(seconds)) return;
    carry += Math.min(.125, Math.max(0, seconds));
    // Fixed ticks keep the collision frame identical across refresh rates.
    while (carry >= step && s.phase === "running") {
      carry -= step;
      s.tick++;
      s.distance += (282 + Math.min(124, s.tick / 90)) * s.speed * step;
      s.vy -= 1600 * s.gravity * step;
      s.y = Math.max(0, s.y + s.vy * step);
      if (!s.y) s.vy = 0;
      const i = nextPlant(s.distance);
      for (let j = i; j <= i + 1; j++) {
        const dx = plantX(j) - s.distance - 203;
        if (Math.abs(dx) < 43 && s.y < 70 + j % 3 * 8) s.phase = "crashed";
      }
      const birdX = s.bird - s.distance;
      if (s.bird >= 0 && Math.abs(birdX - 203) < 46 && Math.abs(s.y - 106) < 38) s.phase = "crashed";
      if (birdX < -60) s.bird = -1;
    }
  }
  function restore(v) {
    if (!v || !["ready", "running", "paused", "crashed"].includes(v.phase) ||
        typeof v.night !== "boolean" || !Number.isSafeInteger(v.tick) || v.tick < 0 ||
        ![v.distance, v.y, v.vy, v.speed, v.gravity, v.bird].every(Number.isFinite) ||
        v.distance < 0 || v.distance > 1e9 || v.speed < .25 || v.speed > 4 || v.gravity < .2 || v.gravity > 2) return false;
    s = {...v}; carry = 0;
    return true;
  }
  function command(op, n) {
    if (op === "night") s.night = !s.night;
    else if (op === "bird") s.bird = s.distance + 1110;
    else if (op === "speed" && n >= .25 && n <= 4) s.speed = n;
    else if (op === "gravity" && n >= .2 && n <= 2) s.gravity = n;
    else return false;
    return true;
  }
  return {start, jump, pause, advance, command, plantX, nextPlant, restore, snapshot: () => ({...s}),
    hold(value) { frozen = value; carry = 0; }, get frozen() { return frozen; }};
}

function sunskipperScene(game, canvas, invalidate) {
  const g = canvas.getContext("2d", {alpha: false}), ground = 477;
  const ink = "#28223e", jade = "#85edc8", cream = "#fff0be";
  function resize() {
    const ratio = Math.min(2, Math.max(1, canvas.clientWidth * devicePixelRatio / 1280));
    canvas.width = Math.round(1280 * ratio); canvas.height = Math.round(600 * ratio);
    g.setTransform(canvas.width / 1280, 0, 0, canvas.height / 600, 0, 0);
    g.lineJoin = g.lineCap = "round";
  }
  resize();
  new ResizeObserver(() => { resize(); invalidate(); }).observe(canvas);
  const paths = new Map();
  function paint(d, fill, edge, width = 3) {
    let p = paths.get(d);
    if (!p) { p = new Path2D(d); paths.set(d, p); }
    if (fill) { g.fillStyle = fill; g.fill(p); }
    if (edge) { g.strokeStyle = edge; g.lineWidth = width; g.stroke(p); }
  }
  function rect(x, y, w, h, color) { g.fillStyle = color; g.fillRect(x, y, w, h); }
  function spot(x, y, rx, ry, color) {
    g.beginPath(); g.ellipse(x, y, rx, ry, 0, 0, 2 * Math.PI); g.fillStyle = color; g.fill();
  }
  function at(x, y, scale, fn) {
    g.save(); g.translate(x, y); g.scale(scale, scale); fn(); g.restore();
  }
  const frac = n => n - Math.floor(n), rand = n => frac(Math.sin(n * 8.3174) * 731.9);
  function sky(night, t) {
    const shade = g.createLinearGradient(0, 0, 0, 415);
    const palette = night ? ["#201e52","#514589","#a35f9d","#ea8286"] : ["#60bfd5","#a2dbd5","#ffcf92","#fb856f"];
    palette.forEach((v, i) => shade.addColorStop([0, .36, .73, 1][i], v));
    rect(0, 0, 1280, 600, shade);
    if (night) {
      for (let i = 1; i <= 100; i++) {
        const size = .7 + rand(i + 81);
        g.globalAlpha = .6 + .35 * Math.sin(i + t * 2);
        spot(1280 * rand(i), 285 * rand(i + 500), size, size, "#fff6dd");
      }
      g.globalAlpha = 1;
    }
    const halo = g.createRadialGradient(939, 242, 90, 939, 242, 284);
    halo.addColorStop(0, night ? "#a0b4ff70" : "#ffed8eae"); halo.addColorStop(1, "#fff9a300");
    rect(630, 0, 620, 540, halo);
    if (night) {
      at(922, 209, 1, () => paint("M31 -98 A100 100 0 1 0 95 38 A94 94 0 0 1 31 -98", "#ffebbe"));
    } else {
      g.save(); g.beginPath(); g.arc(939, 242, 116, 0, Math.PI * 2); g.clip();
      rect(816, 103, 250, 150, "#fff7c2");
      for (let y = 256; y < 361; y += 15) rect(816, y, 250, 12 - (y - 256) / 20, "#fff4b4");
      g.restore();
    }
    for (let i = 1; i <= 11; i++) {
      const x = frac(rand(i) - .00045 * t) * 1560 - 220;
      at(x, 78 + 190 * rand(i + 31), .34 + rand(i + 81) * .85, () => {
        paint("M0 12 Q19 4 45 6 Q62 -17 98 -8 Q117 -25 152 -14 Q167 -8 179 -1 Q211 0 236 12Z", night ? "#cbbaf421" : "#fff9d54f");
        rect(91, 18, 99, 2, night ? "#e9daef25" : "#ffeacc8a");
      });
    }
    for (let i = 0; i < 5; i++) {
      at(720 + i * 28 - 16 * Math.cos(t / 4), 172 - i * 11 + Math.sin(t + i) * 7, .4 + .13 * (i % 3), () => {
        paint("M-15 -5 Q-6 -5 0 1 Q6 -5 15 -5", null, night ? "#fcd8b5" : "#764c65", 2.7);
      });
    }
  }
  function mesa(face, light) {
    paint("M-160 148 L-93 90 L-81 88 L-70 46 L-61 43 L-54 4 L-46 4 L-43 -8 L33 -8 L38 -2 L60 -1 L64 21 L69 27 L77 85 L93 90 L106 112 L167 148Z", face);
    paint("M-47 -8 H3 L8 14 L-21 17 L-34 63 L-28 24 L-47 29 L-64 63 L-54 4 L-47 3Z M-66 65 L-38 62 L-57 84 H-77Z M-26 37 L-12 34 L-17 93 L-28 108Z", light);
    paint("M19 4 L30 46 L23 74 L19 25Z M48 28 L56 41 L66 87 L54 85Z", "#1b24471d");
  }
  function terrain(distance, night) {
    for (let i = -1; i < 9; i++) {
      const x = i * 197 - distance * .065 % 197;
      at(x, 275 + 24 * Math.sin(i), .95, () => paint("M-41 159 L14 100 L31 96 L67 44 L100 51 L128 78 L170 85 L240 157Z", night ? "#74578e" : "#ed8a70"));
    }
    for (let i = -1; i < 5; i++) {
      const n = i + Math.floor(distance * .13 / 353);
      at(i * 353 - distance * .13 % 353 + 81, 415 - 143 * (.7+rand(n)*.82), .74+rand(n)*.85,
        () => mesa(night ? "#4b477d" : "#b05a63", night ? "#956486" : "#dc7463"));
    }
    rect(0, 405, 1280, 76, night ? "#4b477d" : "#b05a63");
    for (let i = -1; i < 6; i++) {
      const x = i * 270 - distance * .25 % 270;
      at(x, 372, 1, () => paint("M-8 58 L48 37 L88 40 L134 12 L182 8 L228 29 L304 53 V107 H-8Z", night ? "#333569" : "#89465b"));
    }
    for (let i = -1; i < 16; i++) {
      const n = i + Math.floor(distance * .38 / 101);
      const scale = .2 + rand(n+21) * .63;
      at(i * 101 - distance * .38 % 101, 448, scale, () => {
        paint("M-25 0 L-21 -16 L-9 -21 L-6 -39 L-4 -43 L-2 -22 L18 -19 L27 0Z", night ? "#212a52" : "#633b54");
        paint("M0 -5 V-64 M0 -27 Q21 -25 18 -48 M-2 -39 Q-17 -39 -14 -55", null, night ? "#232951" : "#6e3954", 8);
      });
    }
    rect(0, 443, 1280, 34, night ? "#33305a" : "#763f51");
    rect(0, 455, 1280, 20, night ? "#474068" : "#c97057");
    for (let i = -1; i < 32; i++) {
      const x = i * 45 - distance * .64 % 45;
      at(x, 478, .55, () => paint("M-30 0 Q-28 -28 -20 -12 L-15 -34 L-8 -16 L3 -25 L8 -10 L21 -26 L18 -10 L36 -4 V0Z", night ? "#292645" : "#874552"));
    }
    rect(0, 476, 1280, 124, night ? "#322442" : "#753645");
    rect(0, 476, 1280, 23, night ? "#8675b2" : "#f29a5d");
    rect(0, 476, 1280, 5, night ? "#ffcba7" : "#ffda86");
    for (let i = -1; i <= 22; i++) {
      const n = i + Math.floor(distance / 68), x = i * 68 - distance % 68;
      at(x, 499, 1, () => paint("M-2 -3 L13 -9 H39 L47 0 L27 12 L24 26 L12 33 L3 14 Z", night ? "#574875" : "#b85a48"));
      rect(x + 3, 483 + rand(n) * 4, 34 * rand(n+7), 3, night ? "#b8a6ce" : "#ffbe70");
      rect(x + 17, 506 + rand(n) * 30, 18 * rand(n+2), 4, "#482840");
    }
    for (let i = -1; i < 12; i++) {
      const x = i * 140 - distance * 1.24 % 140;
      at(x, 556, 1, () => paint("M-10 40 L15 18 L58 20 L75 2 L106 14 L134 0 L182 40 V65 H-10Z", night ? "#17172f" : "#44243b"));
    }
  }
  function cactus(i) {
    g.scale(i % 2 ? -1 : 1, 1 + i % 3 * .1);
    paint("M-12 0 L-12 -21 Q-34 -20 -34 -36 V-49 Q-34 -60 -23 -54 L-22 -35 L-12 -34 V-63 C-12 -80 12 -80 12 -63 L12 -44 H19 V-57 C19 -67 32 -67 32 -57 V-42 Q32 -30 12 -30 V0Z", "#22665f", ink, 4);
    paint("M-5 -65 L-5 -2 M25 -56 L25 -42 Q25 -37 12 -37 M-27 -46 L-27 -39", null, "#82ce93", 4);
    paint("M1 -75 Q-14 -91 -2 -88 Q4 -100 7 -86 Q23 -89 9 -75Z", "#fa6951", ink, 3);
    paint("M-22 1 L-33 -10 L-14 -4 L-12 -13 L-5 -5 L13 -10 L10 -5 L24 -10 L19 1Z", "#553047");
  }
  function glider(t) {
    const flap = Math.sin(t * 12);
    g.save(); g.translate(0, flap * 2);
    paint("M-33 0 L-10 -2 L16 -14 L33 -5 L17 -2 L4 7 L-16 9Z", cream, ink, 3);
    g.scale(1, .35+.65*flap);
    paint("M4 1 L-31 -29 L-14 -5 L-18 1Z", "#e0676b", ink, 3); g.restore();
  }
  function courier(s, t) {
    const idle = s.phase === "ready";
    spot(200, ground - 1, Math.max(14, 47-s.y*.15), 5, "#50283670");
    at(203, ground - s.y - 3, 1, () => {
      g.translate(0, Math.sin(t * (idle ? 3 : 11)) * 1.5);
      g.rotate(s.phase === "crashed" ? .24 : Math.max(-.24,Math.min(.2, -s.vy*.0004)));
      if (s.phase === "running") {
        for (let i = 0; i < 13; i++) {
          const u = frac(t * 1.75 + rand(i+1));
          g.globalAlpha = 1-u;
          rect(-35 - u * 118, -8 + (rand(i+36)-.5) * (35*u+7), (1-u)*19, 2, i%2 ? jade : cream);
        }
        g.globalAlpha = 1;
      }
      paint("M-49 -12 Q-23 -4 21 -14 L54 -25 L43 -6 Q3 8 -42 -2Z", jade, ink, 4);
      paint("M-23 -11 L-21 -29 Q-18 -39 -3 -42 L13 -41 L8 -33 L26 -23 L22 -15 L2 -19 L-13 -11Z", "#d96544", ink, 4);
      paint("M9 -16 L3 -27 L21 -28 L31 -36 M-14 -27 L-29 -17 L-19 -12", null, ink, 7);
      paint("M-8 -33 Q-28 -37 -28 -54 C-28 -91 29 -91 29 -52 Q23 -31 -8 -33Z", "#ffa948", ink, 4);
      paint("M-18 -68 Q-10 -78 4 -76 L-7 -70Z", cream);
      paint("M-7 -62 Q9 -69 30 -64 L34 -53 Q31 -43 18 -43 L-3 -44 Q-11 -51 -7 -62Z", "#27314c", ink);
      paint("M1 -58 Q12 -63 25 -59 L21 -55 H-1Z", jade);
      spot(-15,-50,7,7,ink); spot(-15,-50,4,4,cream);
      at(-11,-34,1, () => {
        g.rotate(Math.sin(t * 10)*.055);
        paint("M2 2 Q-32 -12 -45 0 Q-62 8 -78 -9 L-65 -8 L-68 -16 Q-53 -5 -43 -12 Q-26 -22 0 -7Z", "#ff5048", ink, 3);
        paint("M-18 -4 Q-33 -12 -43 -6", null, "#ffb352", 2);
      });
      spot(25,-12,4,3,cream);
    });
  }
  return function draw(s) {
    const t = s.tick / 120;
    sky(s.night, t); terrain(s.distance, s.night);
    const first = game.nextPlant(s.distance);
    for (let i = first; i <= first + 3; i++) {
      const x = game.plantX(i) - s.distance;
      if (x > -50 && x < 1330) at(x,ground,1,() => cactus(i));
    }
    if (s.bird >= 0) at(s.bird-s.distance,ground-135+Math.sin(t*4)*5,1.2,() => glider(t));
    courier(s,t);
  };
}

if (typeof module !== "undefined") module.exports = {createSunskipper};
