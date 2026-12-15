import assert from "node:assert/strict";
import test from "node:test";
import {createDrivers, driverEvent, rgba, ruleLabel} from "./drivers.js";

test("driver panel renders only complete eight-bit RGBA samples", () => {
  assert.equal(rgba([255, 0, 0, 255]), "#FF0000FF");
  assert.equal(rgba([0, 255, 0, 255]), "#00FF00FF");
  assert.equal(rgba([0, 0, 0, 255]), "#000000FF");
  for (const value of [null, "[redacted]", [0, 0, 0], [-1, 2, 3, 4],
      [256, 1, 1, 1], [10, 20, 30, 0.5], [0, 1, 2, "255"]]) {
    assert.equal(rgba(value), "");
  }
});

test("rule previews use scope and byte counts without payloads", () => {
  for (const [scope, label] of [["http", "HTTP"], ["ws", "WebSocket"], ["both", "HTTP + WebSocket"]]) {
    assert.equal(ruleLabel({scope, fromBytes: 5, toBytes: 14, from: "private", to: "private"}),
      label + " · 5 B → 14 B");
  }
  for (const value of [null, {scope: "both"}, {scope: "http", fromBytes: -1, toBytes: 2},
      {scope: "private", fromBytes: 1, toBytes: 2}, {scope: "ws", fromBytes: 1, toBytes: "2"}]) {
    assert.equal(ruleLabel(value), "Redacted");
  }
});

test("driver events require a matching provider, topic and sequence", () => {
  for (const name of ["native.rollback", "gfx.swap", "vm.watch", "vm.mutate", "net.trace"]) {
    const data = {driver: name.split(".")[0], event: name, sequence: 12};
    const event = {kind: "bus", name, data};
    assert.ok(driverEvent(event));
    for (const patch of [{driver: "other"}, {event: "other"}, {sequence: 0.5}, {sequence: "12"}]) {
      assert.ok(!driverEvent({...event, data: {...data, ...patch}}));
    }
    assert.ok(!driverEvent({...event, kind: "mcp"}));
    assert.ok(!driverEvent({...event, data: null}));
  }
  assert.ok(!driverEvent({kind: "bus", name: "other", data: {event: "other", driver: "other", sequence: 1}}));
});

test("losing the target clears driver data and ignores in-flight results", async t => {
  const original = globalThis.document;
  globalThis.document = {hidden: false, addEventListener() {}};
  t.after(() => {
    if (original === undefined) delete globalThis.document;
    else globalThis.document = original;
  });
  const elements = new Map();
  const make = () => ({
    children: [],
    append(...items) { this.children.push(...items); },
    replaceChildren(...items) { this.children = items; }
  });
  function get(id) {
    if (!elements.has(id)) elements.set(id, make());
    return elements.get(id);
  }
  let target = "demo", resolveGraph, calls = 0;
  const errors = [], trees = [];
  const drivers = createDrivers({get, make, empty: (title, hint) => [title, hint],
    current: () => ({target, drivers: [], events: []}), report: e => errors.push(e),
    showNodes: nodes => trees.push(nodes),
    api: path => {
      calls++;
      if (path.startsWith("graph")) return new Promise(resolve => { resolveGraph = resolve; });
      return Promise.resolve([]);
    }
  });
  drivers.activate("drivers");
  assert.equal(calls, 2);
  assert.match(get("driver-events").children[0][0], /Waiting/);
  target = "";
  drivers.activate("drivers");
  resolveGraph([{id: "old", kind: "vdp", provider: "native"}]);
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(calls, 2);
  assert.deepEqual(errors, []);
  assert.deepEqual(trees, [[], []]);
  assert.equal(get("driver-state").textContent, "No target selected");
  assert.match(get("driver-list").children[0][1], /voodoo vdp connect/);
  assert.match(get("driver-events").children[0][0], /No driver events/);
  assert.match(get("driver-mods").children[0][1], /Connect a target/);
  assert.equal(get("driver-previews").hidden, true);
});
