"use strict";
const assert = require("node:assert/strict");
class Element {
  children = new Set();
  setAttribute(k,v) { this[k] = v; }
  append(el) { this.children.add(el); el.parent = this; }
  remove() { this.parent.children.delete(this); }
}
class Style {
  values = new Map();
  setProperty(k,v,p) { if (v) this.values.set(k,[v,p]); else this.values.delete(k); }
  getPropertyValue(k) { return this.values.get(k)?.[0] || ""; }
  getPropertyPriority(k) { return this.values.get(k)?.[1] || ""; }
}
class Canvas {
  width = 640; height = 400;
  ownerDocument = document;
  style = new Style();
  getContext(kind) { return this.ctx ??= kind === "2d" ? new Raster(this) : new GL(this); }
  hasAttribute() { return true; }
  getRootNode() { return document; }
}
class Raster {
  constructor(canvas) { this.canvas = canvas; }
  fillRect() {}
}
class GL {
  constructor(canvas) { this.canvas = canvas; }
  handles = new Set();
  createProgram() {
    const p = {shaders:[], values:{gain:1,color:[1,0,0]}};
    this.handles.add(p);
    return p;
  }
  deleteProgram(p) { this.handles.delete(p); }
  isProgram(p) { return this.handles.has(p); }
  getAttachedShaders(p) { return p.shaders; }
  createShader(type) { return {type}; }
  shaderSource(s, source) { s.source = source; }
  getShaderSource(s) { return s.source; }
  compileShader(s) { s.ok = s.source !== "broken"; }
  getShaderInfoLog() { return "bad syntax"; }
  getShaderParameter(s,k) { return k===this.SHADER_TYPE ? s.type : s.ok; }
  attachShader(p,s) { p.shaders.push(s); }
  deleteShader() {}
  useProgram(p) { this.current = p; }
  linkProgram(p) { p.linked = true; }
  getParameter(k) { if (k===this.CURRENT_PROGRAM) return this.current; }
  getProgramParameter(p,k) {
    if (k===this.ACTIVE_UNIFORMS) return 2;
    if (k===this.LINK_STATUS) return p.linked;
    return 0;
  }
  getActiveUniform(p,i) { return {name:i?"color":"gain",type:i?this.FLOAT_VEC3:this.FLOAT,size:1}; }
  getUniformLocation(p,name) { return {p,name}; }
  getUniform(p,l) { assert.equal(p,l.p); return p.values[l.name]; }
  uniform1f(l,v) { assert.equal(l.p,this.current); this.current.values[l.name] = v; }
  uniform3fv(l,v) { this.uniform1f(l,[...v]); }
  drawArrays() { this.drawn = this.current; if (this.fail) throw Error("draw failure"); }
}
Object.assign(GL.prototype, {
  FLOAT:1,FLOAT_VEC3:2,ACTIVE_UNIFORMS:3,CURRENT_PROGRAM:4,LINK_STATUS:5,
  SHADER_TYPE:6,VERTEX_SHADER:7,FRAGMENT_SHADER:8,COMPILE_STATUS:9
});
class GL2 extends GL {}
Object.defineProperties(GL2.prototype,Object.getOwnPropertyDescriptors(GL.prototype));
Object.assign(GL2.prototype,{
  FLOAT_MAT2x3:10,UNSIGNED_INT:11,ACTIVE_UNIFORM_BLOCKS:12,
  getActiveUniform(p,i) {
    return i ? {name:"weights[0]",type:this.UNSIGNED_INT,size:2} : {name:"basis",type:this.FLOAT_MAT2x3,size:1};
  },
  uniformMatrix2x3fv(l,t,v) { assert.equal(t,false); this.uniform3fv(l,v); },
  uniform1ui(l,v) { this.uniform1f(l,v); }
});
globalThis.crypto ??= require("node:crypto").webcrypto;
Object.assign(globalThis, {
  WebGL2RenderingContext:GL2,
  top:globalThis, HTMLCanvasElement:Canvas, CanvasRenderingContext2D:Raster, WebGLRenderingContext:GL,
  document:{documentElement:new Element(),createElementNS:() => new Element()}, ShadowRoot:class {},
  getComputedStyle:el => ({filter:el.style.getPropertyValue("filter") || "none"})
});
const orig = [Canvas.prototype.getContext,Raster.prototype.fillRect,GL.prototype.drawArrays,GL.prototype.useProgram];
const gl = new Canvas().getContext("webgl"), original = gl.createProgram();
original.shaders = [{type:gl.VERTEX_SHADER,source:"vertex"},{type:gl.FRAGMENT_SHADER,source:"frag"}];
gl.linkProgram(original);
gl.useProgram(original);
require("../instrument.js");
const key = Symbol.for("voodoo.shader.v1"), session = globalThis[key];
session.discover([gl]);
const two = new Canvas().getContext("2d"), style = two.canvas.style;
two.fillRect(0,0,10,10);
style.setProperty("filter","blur(2px)","important");
const [web,canvas] = session.inspect();
assert.equal(canvas.draws,1);
assert.equal(web.programs[0].vertex,"vertex");
assert.deepEqual(web.programs[0].uniforms[1], {name:"color",type:"vec3",size:1,value:[1,0,0]});
const patch = {canvas:web.id,program:web.programs[0].id};
const gain = (mod,value) => session.apply({...patch,mod,uniform:"gain",value});
assert.throws(() => gain("a",[1,2]),/shape/);
gain("a",2);
gain("b",3);
gain("c",4);
session.undo("b");
assert.equal(original.values.gain,4);
session.undo("c");
assert.equal(original.values.gain,2);
gl.uniform1f(gl.getUniformLocation(original,"gain"),99);
gl.drawArrays();
assert.equal(original.values.gain,2);
const fragment = (mod,source) => session.apply({...patch,mod,fragment:source});
fragment("d","alt");
assert.throws(() => fragment("d","broken"),/bad syntax/);
assert.equal(gl.handles.size,2);
gl.drawArrays();
assert.notEqual(gl.drawn,original);
assert.equal(gl.drawn.shaders[1].source,"alt");
assert.equal(gl.drawn.values.gain,2);
assert.equal(gl.current,original);
gl.fail = true;
assert.throws(() => gl.drawArrays(),/draw failure/);
assert.equal(gl.current,original);
gl.fail = false;
fragment("e","alt2");
session.undo("d");
gl.drawArrays();
assert.equal(gl.drawn.shaders[1].source,"alt2");
session.undo("e");
gl.drawArrays();
assert.equal(gl.drawn,original);
assert.equal(gl.handles.size,1);
session.undo("a");
assert.equal(original.values.gain,1);
for (const pass of ["crt","xray","wireframe","edge","thermal","tint"]) session.apply({mod:pass,canvas:canvas.id,pass});
assert.match(style.getPropertyValue("filter"),/^blur\(2px\) url/);
assert.match(style.getPropertyValue("mask-image"),/repeating/);
session.undo("crt");
assert.equal(style.getPropertyValue("mask-image"),"");
assert.equal(document.documentElement.children.size,1);
const gl2 = new GL2(new Canvas()), second = gl2.createProgram();
Object.assign(second.values,{basis:[1,0,0,0,1,0],"weights[0]":2,"weights[1]":3});
gl2.linkProgram(second);
gl2.useProgram(second);
const newer = session.inspect().find(c => c.kind==="webgl2");
const set = (uniform,value) => session.apply({mod:"m",canvas:newer.id,program:newer.programs[0].id,uniform,value});
assert.throws(() => set("weights[0]",[-1,10]),/uint/);
set("weights[0]",[7,8]);
set("basis",[1,2,3,4,5,6]);
assert.equal(second.values["weights[1]"],8);
assert.deepEqual(second.values.basis,[1,2,3,4,5,6]);
session.undo("m");
assert.deepEqual(second.values.basis,[1,0,0,0,1,0]);
assert.equal(second.values["weights[0]"],2);
gl2.linkProgram(second);
assert.throws(() => set("weights[0]",[9,10]),/unlinked/);
gl2.deleteProgram(second);
gain("f",7);
fragment("f","final");
session.close();
assert.equal(gl.handles.size,1);
assert.equal(original.values.gain,1);
assert.equal(document.documentElement.children.size,0);
assert.equal(style.getPropertyValue("filter"),"blur(2px)");
assert.equal(style.getPropertyPriority("filter"),"important");
assert.equal(globalThis[key],undefined);
assert.deepEqual([Canvas.prototype.getContext,Raster.prototype.fillRect,GL.prototype.drawArrays,GL.prototype.useProgram],orig);
