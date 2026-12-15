import assert from "node:assert/strict";
import test from "node:test";
import {driverEvent, rgba, ruleLabel} from "./drivers.js";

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
