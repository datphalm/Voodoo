import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import {test} from "node:test";
import vm from "node:vm";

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
