import assert from "node:assert/strict";
import {test} from "node:test";
import {tab} from "../canvas-companion/browser-fixture.mjs";

test("Request bookkeeping stays private and disappears on reuse, abort or teardown", async () => {
  const page = tab("telemetry-shield"), {w} = page;
  const probe = "https://user:secret@example.invalid/api/v1/science/private?query#fragment";
  const fetch = w.fetch = async () => new Response("ordinary");
  const beacon = () => false;
  w.navigator = Object.create({sendBeacon:beacon});
  class Request extends EventTarget {
    get readyState() { return this.stage ?? 0; }
    get status() { return this.code ?? 0; }
    open() { this.stage = 1; this.code = 0; }
    abort() { this.stage = 0; }
    send() { this.stage = 4; this.code = 200; }
  }
  w.XMLHttpRequest = Request;
  const {open,send,abort} = Request.prototype;
  const root = await page.apply(), [pill,panel] = root.children;
  const [[toggle,clear],list] = [panel.children[0].children,panel.children[1]];
  assert.equal((await w.fetch(probe)).status,204);
  for (const url of ["/ordinary", "/redirect?url=/api/v1/science", "https://notsentry.io/"]) {
    assert.equal((await w.fetch(url)).status,200);
  }
  assert.equal(w.navigator.sendBeacon(probe),true);
  assert.equal(w.navigator.sendBeacon("/ordinary"),false);
  assert(!list.children.some(row => /user|secret|query|fragment|private/.test(row.textContent)));
  root.remove();
  w.dispatchEvent(new Event("popstate"));
  assert(root.isConnected);
  pill.click();
  toggle.click();
  assert.equal((await w.fetch(probe)).status,200);
  assert.equal(w.navigator.sendBeacon(probe),false);
  clear.click();
  assert.match(list.children[0].textContent,/No telemetry/);
  toggle.click();
  const xhr = new Request();
  xhr.__vsProbe = "owned by app";
  let loads = 0;
  xhr.addEventListener("load", () => loads++);
  const start = () => { xhr.open("POST",probe); xhr.send(); };
  start();
  await Promise.resolve();
  assert.equal(loads,1);
  assert.equal(xhr.status,204);
  xhr.open("GET","/ordinary");
  assert.equal(xhr.readyState,1);
  xhr.send();
  assert.equal(xhr.status,200);
  start();
  xhr.abort();
  await Promise.resolve();
  assert.equal(loads,1);
  start();
  xhr.open("GET","/ordinary");
  await Promise.resolve();
  assert.equal(xhr.readyState,1);
  const completed = new Request();
  completed.open("POST",probe);
  completed.send();
  await Promise.resolve();
  assert.equal(completed.status,204);
  start();
  page.undo();
  await Promise.resolve();
  assert.equal(loads,1);
  assert.equal(xhr.__vsProbe,"owned by app");
  for (const req of [xhr,completed]) {
    assert(!Object.hasOwn(req,"readyState"));
    assert(!Object.hasOwn(req,"status"));
  }
  assert.equal(w.fetch,fetch);
  assert(!Object.hasOwn(w.navigator,"sendBeacon"));
  assert.equal(Request.prototype.open,open);
  assert.equal(Request.prototype.send,send);
  assert.equal(Request.prototype.abort,abort);
  await page.apply();
  page.undo();
  Object.preventExtensions(w.navigator);
  await assert.rejects(page.apply(), /Cannot patch sendBeacon/);
  assert.equal(w.fetch,fetch);
  page.undo();
});
