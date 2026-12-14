import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {test} from "node:test";
import vm from "node:vm";
import {tab} from "../canvas-companion/browser-fixture.mjs";

const read = name => readFileSync(new URL(name, import.meta.url), "utf8");
const scripts = [...read("fixture/dino.html").matchAll(/<script>([\s\S]*?)<\/script>/g)].map(m => new vm.Script(m[1]));
const mod = new vm.Script("(() => {\n" + read("mod.js") + "\n})()");

function setup() {
  let now = 0, pending, hud, command;
  const hooks = [], listeners = new Map();
  const element = () => ({dataset:{},style:{},append() {},setAttribute() {}});
  const w = vm.createContext({
    location:{protocol:"file:"},
    document:{createElement:element,querySelector:element},
    requestAnimationFrame(fn) { pending = fn; return 1; },
    cancelAnimationFrame() { pending = null; },
    performance:{now:() => now},
    voodoo:{
      mount(el) { return hud = el; }, style() {},
      listen(el,name,fn) { listeners.set(name,fn); },
      onCleanup(fn) { hooks.push(fn); },
      bus:{on(topic,fn) {
        assert.equal(topic, "runner.command");
        command = fn; return () => { command = null; };
      }}
    }
  });
  w.window = w;
  scripts[0].runInContext(w);
  const game = w.sunskipper;
  mod.runInContext(w);
  const advance = (n, hz=60) => {
    for (let i=0; i<n; i++) {
      now += 1000/hz; game.advance(1/hz); pending(now);
    }
  };
  return {w, game, advance, hud, command, listeners,
    undo() { hooks.reverse().forEach(fn => fn()); assert(!pending && !command); }};
}

test("fixed-step collision, three-second reverse motion and second chance", () => {
  for (const hz of [30,60,120,144]) {
    const {game, hud, advance, command, undo, w} = setup();
    const initial = game.snapshot();
    assert.equal(initial.phase, "ready");
    game.start(); advance(5*hz,hz);
    const crash = game.snapshot();
    assert.equal(crash.phase,"crashed");
    assert.equal(hud.dataset.seconds,"3.00");
    command("rewind");
    advance(Math.round(hz*.45),hz);
    const halfway = game.snapshot();
    assert.equal(hud.dataset.phase,"rewinding");
    assert(halfway.distance < crash.distance && halfway.distance > crash.distance * .49);
    while (game.frozen) advance(1,hz);
    const restored = game.snapshot();
    assert.equal(restored.phase,"running");
    assert(Math.abs(crash.tick - restored.tick - 360) <= 8, JSON.stringify({hz,crash,restored}));
    advance(Math.round(hz*2.7),hz);
    game.jump(); advance(Math.round(hz*.67),hz);
    assert.equal(game.snapshot().phase,"running");
    assert(game.snapshot().distance > crash.distance);
    undo(); assert.deepEqual(game.snapshot(),initial);
    assert(!("__voodooRun" in w));
  }
});

test("commands, branch restoration, paused state and cleanup mid-rewind", () => {
  const {game,advance,command,w,hud,undo,listeners} = setup();
  const initial = game.snapshot();
  game.start(); advance(90);
  const branch = JSON.parse(JSON.stringify(w.__voodooRun));
  for (const bad of [null,{}, "gravity 44","speed 0x","speed 9","bird;night", "night now"]) command(bad);
  assert.equal(hud.dataset.command, undefined);
  for (const cmd of ["speed 3x","gravity 0.4","night","bird"]) {
    command(cmd); assert.equal(hud.dataset.command,cmd);
  }
  const changed = game.snapshot();
  assert.equal(changed.speed,3); assert.equal(changed.gravity,.4);
  assert(changed.night && changed.bird > changed.distance);
  w.__voodooRun = branch; advance(1);
  assert.deepEqual(JSON.parse(JSON.stringify(game.snapshot())),branch);
  advance(120); game.pause(); advance(10);
  const paused = game.snapshot(); advance(10); assert.deepEqual(paused,game.snapshot());
  listeners.get("keydown")({code:"KeyR",preventDefault() {}});
  advance(15);
  assert(game.frozen);
  undo();
  assert.deepEqual(game.snapshot(),initial);
  assert(!game.frozen);
});

test("chrome://dino/ ignores window blur while running and restores blur on cleanup", () => {
  const captureListeners = new Set();
  const hooks = [];
  const element = () => ({dataset:{},style:{},append() {},setAttribute() {},classList:{contains:() => false,toggle() {}}});
  const runner = {
    playing: true, crashed: false, paused: false, inverted: false, invertTimer: 0,
    distanceRan: 10, currentSpeed: 6, runningTime: 500, activated: true, playingIntro: false,
    config: { SPEED: 6 },
    tRex: { xPos: 25, yPos: 93, jumpVelocity: 0, jumping: false, ducking: false, speedDrop: false, reachedMinHeight: false, status: "RUNNING", currentFrame: 0, timer: 0, config: { GRAVITY: 0.6 }, update() {} },
    horizon: { obstacles: [], obstacleHistory: [], obstacleTypes: [], update() {} },
    distanceMeter: { update() {} },
    clearCanvas() {}, stop() { this.playing = false; }, play() { this.playing = true; }, update() {}
  };
  const w = vm.createContext({
    location: { href: "chrome://dino/", protocol: "chrome:", hostname: "dino" },
    document: { createElement: element, querySelector: element, documentElement: element(), body: element() },
    __voodooDinoHost: runner,
    addEventListener(type, fn, capture) { if (type === "blur" && capture) captureListeners.add(fn); },
    removeEventListener(type, fn, capture) { if (type === "blur" && capture) captureListeners.delete(fn); },
    requestAnimationFrame() { return 1; },
    cancelAnimationFrame() {},
    performance: { now: () => 0 },
    voodoo: {
      mount(el) { return el; }, style() {},
      listen(target, type, callback, capture) {
        target.addEventListener?.(type,callback,capture);
        hooks.push(() => target.removeEventListener?.(type,callback,capture));
      },
      onCleanup(fn) { hooks.push(fn); },
      bus: { on() { return () => {}; } }
    }
  });
  w.window = w;
  mod.runInContext(w);
  assert.equal(captureListeners.size, 1);
  let stopped = false;
  for (const fn of captureListeners) fn({ target:vm.runInContext("window",w), stopImmediatePropagation() { stopped = true; } });
  assert.equal(stopped, true);
  stopped = false;
  for (const fn of captureListeners) fn({target:element(), stopImmediatePropagation() { stopped = true; }});
  assert.equal(stopped, false, "Do not swallow blur from focused controls");
  runner.crashed = true;
  stopped = false;
  for (const fn of captureListeners) fn({ target:vm.runInContext("window",w), stopImmediatePropagation() { stopped = true; } });
  assert.equal(stopped, false);
  hooks.reverse().forEach(fn => fn());
  assert.equal(captureListeners.size, 0);
});

test("Restricted channels keep local controls usable without stranding a timeline", async () => {
  const page = tab("dino-multiverse"), {w, document, frames} = page;
  w.BroadcastChannel = class { constructor() { throw Error("unavailable"); } };
  document.querySelector = () => document.body;
  scripts[0].runInContext(w);
  const hud = await page.apply();
  w.sunskipper.start();
  for (let i=0; i<15; i++) page.tick();
  const key = extra => w.dispatchEvent(Object.assign(new Event("keydown", {cancelable:true}), {code:"KeyR"}, extra));
  assert(key({isComposing:true}));
  assert(key({composedPath:() => [{isContentEditable:true}]}));
  assert(!w.sunskipper.frozen);
  hud.remove();
  page.tick();
  assert(hud.isConnected);
  assert(!key());
  assert(w.sunskipper.frozen);
  const [scheduled] = frames.values();
  page.undo();
  assert(!w.sunskipper.frozen);
  scheduled(900);
  assert.equal(frames.size, 0);
  assert(!("__voodooRun" in w));
  await page.apply();
  page.undo();
});

test("Teardown releases the game even when its host rejects restoration", async () => {
  const page = tab("dino-multiverse"), {w,document} = page;
  document.querySelector = () => document.body;
  scripts[0].runInContext(w);
  w.sunskipper.restore = () => { throw Error("obsolete route"); };
  await page.apply();
  page.undo();
  assert(!w.sunskipper.frozen);
  assert(!("__voodooRun" in w));
});
