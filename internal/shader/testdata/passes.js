"use strict";
const assert = require("node:assert/strict");
class Element extends EventTarget {
  children = new Set();
  get isConnected() { return !!this.parent; }
  style = {};
  dataset = {};
  setAttribute(k, v) { this[k] = v; }
  append(child) { this.children.add(child); child.parent = this; }
  remove() { this.parent?.children.delete(this); this.parent = null; }
}
class Canvas extends Element {
  ownerDocument = document;
  get isConnected() { return !this.detached; }
  rect = { left: 1, top: 5.5, width: 201.25, height: 130 };
  getBoundingClientRect() { return this.rect; }
  getRootNode() { return document; }
  hasAttribute(name) { return name === "style"; }
  style = {
    values: new Map(),
    setProperty(k, v, p) { if (v) this.values.set(k, [v, p]); else this.values.delete(k); },
    getPropertyValue(k) { return this.values.get(k)?.[0] || ""; },
    getPropertyPriority(k) { return this.values.get(k)?.[1] || ""; }
  };
}
class GL {
  canvas = new Canvas();
  flags = new Set([this.DEPTH_TEST, this.CULL_FACE]);
  state = [true, 1, 2, 3, 4, 5, 6, [.1, .2, .3, .4], [.4, .6, .8, 1], null];
  reads = 0;
  isEnabled(k) { return this.flags.has(k); }
  getParameter(k) { this.reads++; return this.state[k]; }
  enable(k) { this.flags.add(k); }
  disable(k) { this.flags.delete(k); }
  depthMask(flag) { this.state[0] = flag; }
  blendFunc(a, b) { this.state.splice(1, 4, a, b, a, b); }
  blendFuncSeparate(...v) { this.state.splice(1, 4, ...v); }
  blendEquation(m) { this.state.splice(5, 2, m, m); }
  blendEquationSeparate(...v) { this.state.splice(5, 2, ...v); }
  blendColor(...v) { this.state[7] = v; }
  clearColor(...v) { this.state[8] = v; }
  bindFramebuffer(target, fb) { if (target !== this.READ_FRAMEBUFFER) this.state[9] = fb; }
  deleteFramebuffer(fb) { if (this.state[9] === fb) this.state[9] = null; }
  clear() { this.cleared = this.state[8]; }
  drawArrays(mode) {
    this.draw = { mode, depth: this.flags.has(this.DEPTH_TEST), blend: this.flags.has(this.BLEND) };
    if (this.fail) throw Error("draw failed");
  }
  snapshot() { return structuredClone([this.flags, this.state]); }
}
Object.assign(GL.prototype, {
  DEPTH_WRITEMASK:0, BLEND_SRC_RGB:1, BLEND_DST_RGB:2, BLEND_SRC_ALPHA:3, BLEND_DST_ALPHA:4,
  BLEND_EQUATION_RGB:5, BLEND_EQUATION_ALPHA:6, BLEND_COLOR:7, COLOR_CLEAR_VALUE:8,
  FRAMEBUFFER_BINDING:9, FRAMEBUFFER:10, DEPTH_TEST:11, CULL_FACE:12, BLEND:13,
  FUNC_ADD:14, CONSTANT_ALPHA:15, ONE:16, TRIANGLES:17, LINES:18, COLOR_BUFFER_BIT:19
});
class GL2 extends GL {}
Object.defineProperties(GL2.prototype, Object.getOwnPropertyDescriptors(GL.prototype));
Object.assign(GL2.prototype, {
  DRAW_FRAMEBUFFER:20, READ_FRAMEBUFFER:21, DRAW_FRAMEBUFFER_BINDING:9,
  TRANSFORM_FEEDBACK_ACTIVE:22, TRANSFORM_FEEDBACK_PAUSED:23
});
const observers = new Set();
globalThis.crypto ??= require("node:crypto").webcrypto;
Object.assign(globalThis, {
  top:globalThis, window:new EventTarget(), WebGLRenderingContext:GL, WebGL2RenderingContext:GL2,
  HTMLCanvasElement:Canvas, CanvasRenderingContext2D:class {}, ShadowRoot:class {},
  document:{documentElement:new Element(), body:new Element(), createElement:() => new Element(), createElementNS:() => new Element()},
  getComputedStyle:el => ({ filter:el.style.getPropertyValue("filter") || "none" }),
  ResizeObserver:class {
    constructor(fn) { this.fn = fn; }
    observe() { observers.add(this); }
    disconnect() { observers.delete(this); }
  }
});

const native = GL.prototype.drawArrays;
require("../instrument.js");
const api = globalThis[Symbol.for("voodoo.shader.v1")];
for (const gl of [new GL(), new GL2()]) {
  // Late attachment to a renderer with a non-default clear color and FBO.
  const fb = {};
  gl.state[9] = fb;
  api.discover([gl]);
  const canvas = api.inspect().at(-1).id;
  const pass = name => api.apply({mod:"test", canvas, pass:name});
  pass("xray");
  gl.drawArrays(gl.TRIANGLES);
  assert.equal(gl.draw.depth, true, "do not touch an existing offscreen pass");
  gl.deleteFramebuffer(fb);
  if (gl instanceof GL2) gl.bindFramebuffer(gl.READ_FRAMEBUFFER, {});
  let baseline = gl.snapshot();
  gl.clear(gl.COLOR_BUFFER_BIT);
  assert.notDeepEqual(gl.cleared, baseline[1][8]);
  assert.deepEqual(gl.snapshot(), baseline);
  const check = () => {
    gl.drawArrays(gl.TRIANGLES);
    assert.deepEqual(gl.draw, {mode:gl.TRIANGLES, depth:false, blend:true});
    assert.deepEqual(gl.snapshot(), baseline, "restore all state before returning to host");
  };
  check();
  const reads = gl.reads;
  check();
  assert.equal(gl.reads, reads, "stable draws must not synchronously query the GPU");
  gl.disable(gl.CULL_FACE);
  gl.depthMask(false);
  gl.enable(gl.BLEND);
  gl.blendFuncSeparate(8,7,6,5);
  gl.blendEquationSeparate(3,1);
  gl.blendColor(.8,.9,1,1);
  gl.clearColor(.3,.4,.5,1);
  baseline = gl.snapshot();
  check();
  gl.fail = true;
  assert.throws(() => gl.drawArrays(gl.TRIANGLES), /draw failed/);
  gl.fail = false;
  assert.deepEqual(gl.snapshot(), baseline);
  gl.state = new GL().state;
  gl.flags = new GL().flags;
  gl.canvas.dispatchEvent(new Event("webglcontextrestored"));
  baseline = gl.snapshot();
  check();
  gl.clear(gl.COLOR_BUFFER_BIT);
  assert.deepEqual(gl.snapshot(), baseline);
  // Exercise changing host state, redraws and out-of-order stacked owners.
  for (let i=0; i<128; i++) {
    gl[i & 1 ? "disable" : "enable"](gl.DEPTH_TEST);
    gl[i & 2 ? "disable" : "enable"](gl.CULL_FACE);
    gl[i & 4 ? "disable" : "enable"](gl.BLEND);
    gl.depthMask(!!(i & 8));
    if (i & 16) gl.blendColor(.5, i / 128, .5, 1);
    baseline = gl.snapshot();
    check();
    check();
  }
  gl.enable(gl.DEPTH_TEST);
  baseline = gl.snapshot();
  api.apply({mod:"other", canvas, pass:"tint"});
  gl.drawArrays(gl.TRIANGLES);
  assert.equal(gl.draw.depth,true);
  api.undo("other");
  check();
  pass("wireframe");
  if (gl instanceof GL2) {
    gl.state[gl.TRANSFORM_FEEDBACK_ACTIVE] = true;
    gl.drawArrays(gl.TRIANGLES);
    assert.equal(gl.draw.mode,gl.TRIANGLES,"active transform feedback requires the original primitive");
    gl.state.length = 10;
  }
  gl.drawArrays(gl.TRIANGLES);
  assert.equal(gl.draw.mode, gl.LINES);
  gl.bindFramebuffer(gl.FRAMEBUFFER, fb);
  gl.drawArrays(gl.TRIANGLES);
  assert.equal(gl.draw.mode, gl.TRIANGLES);
  gl.bindFramebuffer(gl.FRAMEBUFFER, null);
  assert.throws(() => pass("invalid"), /Unknown canvas pass/);
  gl.drawArrays(gl.TRIANGLES);
  assert.equal(gl.draw.mode, gl.LINES);
  pass("crt");
  const [overlay] = document.body.children;
  assert.equal(overlay.dataset.voodooCrt, canvas);
  assert.match(overlay.style.cssText, /width:201\.25px/);
  gl.canvas.rect.top = -25;
  window.dispatchEvent(new Event("scroll"));
  assert.match(overlay.style.cssText, /top:-25px/);
  gl.canvas.rect.width = 895.5;
  for (const o of observers) o.fn();
  assert.match(overlay.style.cssText, /width:895\.5px/);
  overlay.remove();
  api.inspect(true);
  assert(overlay.isConnected, "a route remount may replace the overlay alone");
  gl.canvas.detached = true;
  assert(!api.inspect(true).some(item => item.id === canvas));
  gl.canvas.style.setProperty("filter", "blur(1px)", "");
  api.undo("test");
  assert.equal(gl.canvas.style.getPropertyValue("filter"), "blur(1px)");
  assert.deepEqual(gl.snapshot(), baseline);
  assert.equal(document.body.children.size, 0);
  assert.equal(document.documentElement.children.size, 0);
  assert.equal(observers.size, 0);
  gl.drawArrays(gl.TRIANGLES);
  assert.equal(gl.draw.mode, gl.TRIANGLES);
  assert.equal(gl.draw.depth, true);
}
api.close();
assert.equal(GL.prototype.drawArrays, native);
