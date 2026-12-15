import assert from "node:assert/strict";
import { spawnSync } from "node:child_process";
import test from "node:test";
import { fileURLToPath } from "node:url";
import { handle, restore } from "./example.mjs";
import { Subscriptions } from "./subscriptions.mjs";
import { emit, Fault, serve } from "./vdp.mjs";

const dir = fileURLToPath(new URL(".", import.meta.url));
const token = "0123456789abcdef";
const hello = call(1, "vdp.hello", { version: 1, session: "demo", token });
const close = call(2, "vdp.close", {});
const cell = { node: "lamp", name: "power" };

function frame(body) {
  const payload = Buffer.from(body);
  const header = Buffer.alloc(4);
  header.writeUInt32LE(payload.length);
  return Buffer.concat([header, payload]);
}

function call(id, method, params) {
  return frame(JSON.stringify({ jsonrpc: "2.0", id, method, params }));
}

function run(input, status = 0, args = ["example_driver.js"]) {
  const child = spawnSync(process.execPath, args, {
    input: Buffer.concat(input), cwd: dir, timeout: 15000,
    env: { ...process.env, VOODOO_VDP_SESSION: "demo", VOODOO_VDP_TOKEN: token },
  });
  assert.ifError(child.error);
  assert.equal(child.status, status, child.stderr.toString());
  assert(!child.stderr.includes(token) && !child.stdout.includes(token));
  const messages = [];
  let raw = child.stdout;
  while (raw.length) {
    const n = raw.readUInt32LE();
    assert(n > 0 && n <= 1 << 20 && n <= raw.length - 4);
    const msg = JSON.parse(raw.subarray(4, 4 + n));
    assert.equal(msg.jsonrpc, "2.0");
    messages.push(msg);
    raw = raw.subarray(4 + n);
  }
  return messages;
}

test("session validates identity and capabilities before reading", () => {
  for (const [id, methods] of [["..", []], ["demo/", []], ["demo", [" "]],
      ["demo", ["state.unsubscribe"]], ["demo", ["a", "a"]]]) {
    assert.throws(() => serve(id, methods, () => ({}), () => {}), /invalid driver/);
  }
  for (const key of ["", "界".repeat(43)]) assert.throws(() => emit(key, {}), Fault);
});

test("rejects a mismatched session without dispatch", () => {
  const bad = call(7, "vdp.hello", { version: 1, session: "other", token });
  const messages = run([bad, hello], 1);
  assert.equal(messages.length, 1);
  assert.equal(messages[0].error.code, -32001);
});

test("truncation and invalid UTF-8 end the stream", () => {
  for (const bad of [Buffer.alloc(3), Buffer.alloc(4), close.subarray(0, -1),
                     Buffer.from([1, 0, 0, 0, 255])]) {
    assert.equal(run([hello, bad], 1).length, 1);
  }
});

test("raw uint64 revisions reach the handler without rounding", () => {
  const large = frame('{"jsonrpc":"2.0","method":"state.write","id":5,"params":{"expected":18446744073709551615}}');
  const [, result] = run([hello, large, close], 0, ["--input-type=module", "-e",
    'import {serve} from "./vdp.mjs"; serve("demo", ["state.write"], (_, p) => String(p.expected), () => {});']);
  assert.equal(result.result, "18446744073709551615");
});

test("callback and restore errors stay on the error channel", () => {
  const messages = run([hello, call(3, "graph.query", {}), close], 1, ["--input-type=module", "-e",
    'import {serve} from "./vdp.mjs"; const fail = () => {throw Error("private")}; serve("demo", ["graph.query"], fail, fail);']);
  assert.deepEqual(messages.slice(1).map(m => m.error.code), [-32000, -32000]);
  assert(!JSON.stringify(messages).includes("private"));
});

test("invalid handler results fail before partial output", () => {
  for (const value of ["1n", "Infinity", "NaN", "String.fromCharCode(0xd800)", '"x".repeat(1<<20)']) {
    const source = 'import {serve} from "./vdp.mjs"; serve("demo", [], () => ' + value + ', () => {});';
    assert.equal(run([hello, call(3, "graph.query", {})], 1, ["--input-type=module", "-e", source]).length, 1);
  }
});

test("receipts enforce reverse order and restore all writes", () => {
  try {
    const first = handle("state.write", { cell, value: true });
    const last = handle("state.write", { cell, value: false });
    assert.throws(() => handle("rollback", { undoId: first.undoId }), Fault);
    handle("rollback", { undoId: last.undoId });
    assert.equal(handle("state.read", cell).value, true);
  } finally { restore(); }
  assert.equal(handle("state.read", cell).value, false);
});

test("subscriptions close independently and can reuse IDs", () => {
  const watches = new Subscriptions(() => true);
  const filter = { selector: {}, topics: ["lamp.*"], cells: [cell] };
  for (const id of ["a", "b"]) watches.handle("state.subscribe", { id, filter });
  watches.handle("state.unsubscribe", { id: "a" });
  assert.throws(() => watches.handle("state.subscribe", { id: "b", filter }), Fault);
  watches.close();
  assert.throws(() => watches.handle("state.unsubscribe", { id: "b" }), Fault);
  watches.handle("state.subscribe", { id: "b", filter });
});

test("event payload precedes the write reply and cancellation stops delivery", () => {
  const messages = run([hello, call(2, "state.subscribe", { id: "α", filter: { selector: {} } }),
    call(3, "state.write", { cell, value: true }), call(4, "state.unsubscribe", { id: "α" }),
    call(5, "rollback", { undoId: "1" }), close], 0, ["example_driver.js", "--events"]);
  assert.deepEqual(messages.map(m => m.id), [1, 2, undefined, 3, 4, 5, 2]);
  assert.equal(messages[2].method, "event.emit");
  assert.equal(messages[2].params.subscription, "α");
  assert.deepEqual(messages[2].params.event.data, {name:"power", value:true, writable:true, revision:1});
});
