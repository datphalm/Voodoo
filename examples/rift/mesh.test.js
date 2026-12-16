"use strict";
const assert = require("node:assert/strict");
const test = require("node:test");
const {readOBJ, ply} = require("./mesh.js");

const square = "v 0 0 0\nv 2 0 0\nv 2 2 1\nv 0 2 1\n";

test("OBJ maps polygons, signed indices and local material groups", () => {
  const input = square + "mtllib external.mtl\nusemtl blue\nf -4 -3 -2 -1\nusemtl red\nf 1//8 3/1/9 2";
  const {triangles,repeat,vertices} = readOBJ(input);
  assert.equal(triangles,3);
  assert.equal(vertices.length, triangles*repeat*12);
  assert.ok(repeat>1);
  assert.notEqual(vertices[3],vertices[27]);
  assert.ok(vertices.every(Number.isFinite));
});

test("malformed, unbounded and empty geometry is refused", () => {
  for (const input of ["", "v 1 2 3", square+"f 1 2 7", square+"f 0 1 2",
    square+"f -9 3 2",square+"f 2.6 2 3",square+"f 1 2",square+"v Inf 2 3",
    square+"v 1e400 1 1",square+"f "+"1 ".repeat(65),square+"#".repeat(16385)]) {
    assert.throws(()=>readOBJ(input));
  }
});

test("binary PLY bakes a Z-up bend and the active viewport palette", () => {
  const vertices = new Float32Array([0,2,3,0, 6*Math.PI,0,0,0, -6*Math.PI,0,0,0]);
  const colors=[["c86432","00f0cd"]];
  const data=ply(vertices, colors, {angle:360,night:true});
  const view=new DataView(data.buffer);
  const start=Buffer.from(data).indexOf("end_header\n")+"end_header\n".length;
  assert.ok(start>20);
  assert.equal(view.getFloat32(start+4,true),-3);
  assert.equal(view.getFloat32(start+8,true),2);
  assert.deepEqual([...data.slice(start+12,start+15)],[0,240,205]);
  assert.ok(Math.abs(view.getFloat32(start+15,true)-12)<1e-5);
  assert.ok(Math.abs(view.getFloat32(start+23,true)-12)<1e-5);
  assert.equal(data.length,start+3*15+13);
  assert.equal(data[start+45],3);
  assert.equal(view.getInt32(start+54,true),2);
});
