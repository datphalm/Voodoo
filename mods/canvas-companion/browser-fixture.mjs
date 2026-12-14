// Run the shipped injection and teardown code in an isolated, clock-driven tab.
import assert from "node:assert/strict";
import {readFileSync} from "node:fs";
import vm from "node:vm";

const read = path => readFileSync(new URL(path, import.meta.url), "utf8");
const payload = new vm.Script(read("../../internal/cdp/payload.js"));

class Element extends EventTarget {
  constructor(tag) { super(); this.tag = tag; }
  children = [];
  dataset = {};
  style = {};
  attrs = {};
  classList = {toggle() {}};
  setAttribute(k, v) { this.attrs[k] = String(v); }
  append(...nodes) { for (const n of nodes) if (typeof n === "object") this.appendChild(n); }
  appendChild(n) { n.remove(); n.parent = this; this.children.push(n); }
  replaceChildren(...nodes) { for (const n of [...this.children]) n.remove(); this.append(...nodes); }
  remove() {
    if (this.parent) this.parent.children.splice(this.parent.children.indexOf(this), 1);
    this.parent = null;
  }
  get isConnected() { return this.tag === "html" || !!this.parent?.isConnected; }
  click() { this.dispatchEvent(new Event("click")); }
}
function storage() {
  const values = new Map();
  return {
    getItem(k) { return values.get(k) ?? null; },
    setItem(k,v) { values.set(k, String(v)); },
    removeItem(k) { values.delete(k); }
  };
}

export function tab(id) {
  const source = read("../" + id + "/mod.js");
  const manifest = read("../" + id + "/mod.toml");
  const schema = Number(manifest.match(/^schema = (\d+)/m)?.[1] || 1);
  const capabilities = JSON.parse(manifest.match(/^capabilities = (.*)$/m)[1]);
  const channels = new Set(), frames = new Map(), intervals = new Map();
  const events = new EventTarget(), html = new Element("html");
  const document = Object.assign(new EventTarget(), {
    body:new Element("body"), head:new Element("head"), documentElement:html,
    createElement:tag => new Element(tag), createElementNS:(_, tag) => new Element(tag)
  });
  html.append(document.head, document.body);
  let next = 0, now = 0;
  const w = vm.createContext({
    AbortController, Event, Response, URL, document,
    location: new URL("http://127.0.0.1:8000/"),
    sessionStorage:storage(), localStorage:storage(),
    addEventListener:events.addEventListener.bind(events),
    removeEventListener:events.removeEventListener.bind(events),
    dispatchEvent:events.dispatchEvent.bind(events),
    BroadcastChannel:class {
      constructor() { channels.add(this); }
      close() { channels.delete(this); }
      postMessage() {}
    },
    performance:{now:() => now},
    requestAnimationFrame(fn) { frames.set(next,fn); return next++; },
    cancelAnimationFrame(n) { frames.delete(n); },
    setInterval(fn) { intervals.set(++next,fn); return next; },
    clearInterval(n) { intervals.delete(n); }
  }, {codeGeneration:{strings:false, wasm:false}});
  w.window = w.top = w;
  const inject = payload.runInContext(w);
  const mod = vm.runInContext("(async function(voodoo){\n" + source + "\n})", w);
  return {
    w, document, frames, channels,
    async apply() {
      const result = await inject("1", id, mod, {owner:"fixture", app:"test", tab:"one", mod:id, browser:true, schema, capabilities});
      assert.equal(result.ok, true, result.error);
      return document.body.children[0];
    },
    tick(delta = 32) {
      now += delta;
      for (const [n,fn] of [...frames]) { frames.delete(n); fn(now); }
      for (const fn of intervals.values()) fn();
    },
    undo() {
      w.__voodoo?.teardown();
      assert.equal(w.__voodoo, undefined);
      assert.equal(intervals.size + frames.size + channels.size, 0);
      assert.equal(document.head.children.length + document.body.children.length, 0);
    }
  };
}
