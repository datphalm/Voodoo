import assert from "node:assert/strict";
import {test} from "node:test";
import vm from "node:vm";
import {tab} from "../browser-fixture.mjs";

test("HUD follows canvas replacement, respects input and releases the active pass", async () => {
  const page = tab("canvas-xray-shader"), {w} = page;
  const list = [{id:"a",kind:"2d",width:10,height:8,draws:2}];
  let applied, failed = false;
  const calls = [];
  w.shader = {
    inspect(summary) {
      calls.push(summary);
      if (failed) throw Error("unavailable");
      return list;
    },
    apply(arg) { applied = arg; },
    undo(id) { assert.equal(id,"canvas-xray-shader"); applied = undefined; }
  };
  vm.runInContext('window[Symbol.for("voodoo.shader.v1")] = shader', w);
  const key = (key, extra) => w.dispatchEvent(Object.assign(new Event("keydown"), {key}, extra));
  const hud = await page.apply();
  assert.equal(await page.apply(), hud);
  const [counter, source] = hud.children[0].children;
  assert.equal(source.textContent, "2d");
  list.push({id:"b",kind:"webgl2",width:200,height:80,draws:8});
  page.tick();
  assert.equal(source.textContent, "webgl2 · 2/2");
  assert.equal(counter.textContent, "8 draws");
  key("1", {composedPath:() => [{isContentEditable:true}]});
  key("2", {isComposing:true});
  key("3", {repeat:true});
  assert.equal(applied, undefined);
  key("1");
  assert.equal(applied.canvas,"b");
  assert.equal(applied.pass,"xray");
  failed = true;
  page.tick();
  assert.equal(counter.textContent,"Unavailable");
  key("0");
  assert.equal(applied, undefined);
  failed = false;
  source.click();
  page.tick();
  key("2");
  assert.equal(applied.canvas,"a");
  assert.equal(applied.pass,"crt");
  hud.remove();
  list.shift();
  page.tick();
  assert(hud.isConnected);
  assert.equal(applied, undefined);
  assert.equal(hud.dataset.mode,"original");
  assert(calls.every(Boolean),"HUD must not request shader sources or uniforms");
  key("3");
  assert.equal(applied.pass,"wireframe");
  page.undo();
  key("1");
  assert.equal(applied,undefined);
  list.length=0;
  const again=await page.apply();
  assert.equal(again.children[0].children[1].textContent,"Waiting");
  list.push({id:"small",kind:"2d",width:16,height:16}, {id:"large",kind:"2d",width:800,height:600});
  page.tick();
  key("2");
  assert.equal(applied.canvas,"large");
  page.undo();
});
