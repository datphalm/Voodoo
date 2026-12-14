import assert from "node:assert/strict";
import {test} from "node:test";
import {tab} from "../browser-fixture.mjs";

test("Companion pauses while hidden, remounts and cancels even animation frame zero", async () => {
  const page = tab("canvas-companion"), {w,document,frames} = page;
  const motion = new EventTarget(), transforms = [];
  const ctx = new Proxy({
    createLinearGradient:() => ({addColorStop(){}}),
    setTransform:x => transforms.push(x)
  }, {get:(obj,key) => obj[key] ?? (() => {})});
  const create = document.createElement;
  document.createElement = tag => Object.assign(create(tag), {getContext:() => ctx});
  w.matchMedia = () => motion;
  w.devicePixelRatio = 2;
  const home = await page.apply(), [canvas, bubble] = home.children;
  assert.equal(canvas.width,224);
  home.click();
  assert(!bubble.hidden && bubble.textContent);
  assert.equal(frames.size, 1);
  document.hidden = true;
  document.dispatchEvent(new Event("visibilitychange"));
  assert.equal(frames.size, 0);
  home.remove();
  w.devicePixelRatio = 3;
  document.hidden = false;
  document.dispatchEvent(new Event("visibilitychange"));
  assert(home.isConnected);
  assert.equal(canvas.width,336);
  assert.equal(transforms.at(-1),3);
  motion.matches = true;
  motion.dispatchEvent(new Event("change"));
  page.tick();
  assert.equal(frames.size,0);
  page.undo();
  motion.matches = false;
  w.dispatchEvent(new Event("resize"));
  assert.equal(frames.size,0);
  await page.apply();
  assert.equal(frames.size,1);
  page.undo();
  document.createElement = tag => Object.assign(create(tag), {getContext:() => null});
  await assert.rejects(page.apply(), /2D canvas/);
  page.undo();
});
