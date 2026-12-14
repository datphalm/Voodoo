import { test } from "node:test";
import assert from "node:assert/strict";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { runInNewContext } from "node:vm";
import { webcrypto } from "node:crypto";
import { execFileSync } from "node:child_process";
import { fileURLToPath } from "node:url";

if (process.platform === "win32") test("Code launcher isolates peer homes and restores the caller on success and failure", t => {
  const root = mkdtempSync(join(tmpdir(), "voodoo-pair-test-"));
  t.after(() => rmSync(root, { recursive: true, force: true }));
  execFileSync("powershell.exe", ["-NoProfile", "-NonInteractive", "-File", "vscode-coop.test.ps1", root], {
    cwd: fileURLToPath(new URL(".", import.meta.url)), timeout: 30000,
    env: { ...process.env, TEMP: root, TMP: root, HOME: root, USERPROFILE: root, APPDATA: root, LOCALAPPDATA: root }
  });
});

if (process.platform === "win32") test("demo cleanup only removes its own profile and selected mods", () => {
  execFileSync("powershell.exe", ["-NoProfile", "-NonInteractive", "-Command", String.raw`
    $ErrorActionPreference = "Stop"
    . ./common.ps1
    $calls = [Collections.Generic.List[string]]::new()
    function Invoke-Voodoo($Voodoo, $Arguments) {
        switch ($Arguments[0]) {
            "sidecar" { return @{ running = $true } }
            "top" { return @{ targets = @(
                @{ id = "local"; mods = @("window-portal") }
                @{ id = "chrome:isolated"; mods = @("dino-multiverse") }
                @{ id = "chrome"; mods = @("other") }
            ) } }
            "undo" { $calls.Add(($Arguments -join " ")) }
        }
    }
    Clear-VoodooLocalDemo fixture
    Clear-VoodooChromeDemo fixture
    if ($calls.Count -ne 2 -or $calls[0] -ne "undo --mod window-portal --app local" -or
        $calls[1] -ne "undo --mod dino-multiverse --app chrome --isolated") { throw "Unexpected rollback $calls" }

    $base = [IO.Path]::GetTempPath()
    $root = Join-Path $base ("voodoo-code-" + [guid]::NewGuid().ToString("N"))
    $other = Join-Path $base ("other-" + [guid]::NewGuid().ToString("N"))
    [void][IO.Directory]::CreateDirectory($other)
    [void][IO.Directory]::CreateDirectory($root)
    try {
        try { Remove-VoodooDemoDirectory $other; throw "Accepted unrelated profile" }
        catch { if ($_.Exception.Message -notlike "Unexpected demo directory *") { throw } }
        $link = Join-Path $root "profile"
        $null = New-Item -ItemType Junction -Path $link -Target $other
        try {
            try { Remove-VoodooDemoDirectory $root; throw "Accepted a junction" }
            catch { if ($_.Exception.Message -notlike "Linked demo directory *") { throw } }
        } finally { [IO.Directory]::Delete($link) }
        Remove-VoodooDemoDirectory $root
        if ((Test-Path -LiteralPath $root) -or !(Test-Path -LiteralPath $other)) { throw "Unexpected deletion" }
    } finally {
        if (Test-Path -LiteralPath $root) { [IO.Directory]::Delete($root) }
        [IO.Directory]::Delete($other)
    }
  `], { cwd: fileURLToPath(new URL(".", import.meta.url)), timeout: 30000 });
});

const source = path => readFileSync(new URL("../../" + path, import.meta.url), "utf8");

// Run the real injected lifecycle with deterministic transports and no desktop.
class Element extends EventTarget {
  children = [];
  dataset = {};
  style = { setProperty(k, v) { this[k] = v; } };
  classList = { toggle() {} };
  value = "";
  scrollLeft = 0; scrollTop = 0;
  offsetTop = 30; offsetLeft = 16;
  clientWidth = 400; clientHeight = 200;
  selectionStart = 0; selectionEnd = 0;
  setAttribute(key, value) { this[key] = value; }
  getAttribute(key) { return this[key]; }
  removeAttribute(key) { delete this[key]; }
  setSelectionRange(start, end, direction) {
    this.selectionStart = start;
    this.selectionEnd = end;
    this.selectionDirection = direction;
  }
  append(...els) { for (const el of els) this.appendChild(el); }
  prepend(el) { el.remove(); this.children.unshift(el); el.parent = this; }
  appendChild(el) { el.remove(); this.children.push(el); el.parent = this; return el; }
  replaceChildren(...els) { this.children.length = 0; this.append(...els); }
  remove() {
    if (this.parent) this.parent.children = this.parent.children.filter(e => e !== this);
    this.parent = null;
  }
  get firstChild() { return this.children[0]; }
  get parentNode() { return this.parent; }
}

async function mount(id, customize = () => {}) {
  const document = Object.assign(new EventTarget(), {
    head: new Element(), body: new Element(),
    getElementById: name => document.body.children.find(el => el.id === name),
    createElement: () => new Element(), createElementNS: () => new Element()
  });
  const window = new EventTarget();
  window.top = window;
  const tasks = new Set();
  const schedule = fn => { tasks.add(fn); return fn; };
  const clear = fn => tasks.delete(fn);
  const context = {
    document, window, AbortController, performance, crypto: webcrypto, TextEncoder, btoa,
    location: { protocol: "vscode-file:", hostname: "vscode-app", pathname: "/workbench.html" },
    setInterval: schedule, clearInterval: clear, setTimeout: schedule, clearTimeout: clear,
    requestAnimationFrame: schedule, cancelAnimationFrame: clear
  };
  const handlers = new Map();
  const room = {
    self: { id: "self" }, ready: Promise.resolve(), outbox: [], closed: false,
    peers: () => [], close() { this.closed = true; },
    on(event, callback) { handlers.set(event, callback); },
    send(data, options) {
      if (this.closed) return false;
      this.outbox.push({ data: structuredClone(data), ...options });
      return true;
    },
    emit(event, data, msg = { from: "vr_bridge" }) { return handlers.get(event)?.(data, msg); }
  };
  const payload = runInNewContext(source("internal/cdp/payload.js"), context);
  const script = runInNewContext("(async voodoo => {\n" + source("mods/" + id + "/mod.js") + "\n})", context);
  const result = await payload("rev", "mod.js", api => {
    api.room = (_key, opts) => { room.opts = opts; return room; };
    customize({ api, context, room });
    return script(api);
  }, { mod: id, owner: "fixture", app: "code" });
  assert.equal(result.ok, true, result.error);
  return { room, tasks, context, document, panel: document.body.firstChild, undo() {
    window.__voodoo.teardown();
    assert.deepEqual(document.body.children, []);
    assert.deepEqual(document.head.children, []);
    assert.equal(tasks.size, 0);
    assert.equal(window.__voodoo, undefined);
  } };
}

async function pair(t) {
  const peers = await Promise.all([mount("vscode-live-coop"), mount("vscode-live-coop")]);
  for (const p of peers) {
    p.status = p.panel.children[0].children[1];
    [p.input, , p.caret] = p.panel.children[1].children;
    p.edit = (pos, remove, text) => {
      p.input.value = p.input.value.slice(0, pos) + text + p.input.value.slice(pos + remove);
      p.input.setSelectionRange(pos + text.length, pos + text.length);
      p.input.dispatchEvent(new Event("input"));
    };
    t.after(() => {
      p.undo();
      assert.equal(p.room.closed, true);
      p.room.outbox.length = 0;
      p.edit(0, 0, "stale");
      assert.equal(p.room.outbox.length, 0);
    });
  }
  function flush() {
    let steps = 0;
    while (peers.some(p => p.room.outbox.length)) {
      assert.ok(++steps < 64, "echo loop");
      peers.forEach(({ room }, index) => {
        for (const frame of room.outbox.splice(0)) {
          assert.ok(Buffer.byteLength(JSON.stringify(frame)) < 64000);
          peers[1 - index].room.emit(frame.event, frame.data);
        }
      });
    }
  }
  flush();
  for (const p of peers) {
    assert.equal(p.input.readOnly, false);
    assert.equal(p.status.textContent, "Live");
    assert.equal(p.caret.hidden, false);
  }
  return [...peers, flush];
}

test("VS Code peers converge on simultaneous Unicode edits and retain local carets", async t => {
  const [a, b, flush] = await pair(t);
  const start = a.input.value;
  a.edit(0, 0, "🌲\n");
  b.edit(start.length, 0, "\n你好");
  flush();
  assert.equal(a.input.value, "🌲\n" + start + "\n你好");
  assert.equal(a.input.value, b.input.value);
  assert.equal(a.input.selectionStart, 3);
  assert.equal(b.input.selectionStart, b.input.value.length);
  a.edit(0, 2, "🌞"); // replacement with a common high surrogate
  b.edit(0, 0, "β");
  flush();
  assert.equal(a.input.value, b.input.value);
  assert.ok(a.input.value.isWellFormed());
  assert.ok(a.input.value.includes("🌞") && a.input.value.includes("β"));
  for (let i = 0; i < 120; i++) {
    a.edit(0, 0, "A");
    b.edit(0, 0, "B");
    flush();
    assert.equal(a.input.value, b.input.value);
    assert.ok(/^(AB|BA)/.test(a.input.value));
  }
  a.edit(0, 240, "done");
  b.edit(0, 240, "ok");
  flush();
  assert.equal(a.input.value, b.input.value);
  assert.match(a.input.value, /^(doneok|okdone)/);
});

test("VS Code defers remote changes through IME composition and bounds frames", async t => {
  const [a, b, flush] = await pair(t);
  const old = a.input.value;
  a.input.dispatchEvent(new Event("compositionstart"));
  a.edit(0, 0, "ä");
  b.edit(old.length, 0, "Ü");
  flush();
  assert.equal(a.input.value, "ä" + old);
  a.input.dispatchEvent(new Event("compositionend"));
  flush();
  assert.equal(a.input.value, "ä" + old + "Ü");
  assert.equal(a.input.value, b.input.value);
  a.edit(0, a.input.value.length, "x".repeat(4096));
  flush();
  b.edit(0, 4096, "<".repeat(4096));
  flush();
  assert.equal(a.input.value, b.input.value);
  assert.equal(a.input.value.length, 4096);
});

test("VS Code rejects invalid anchors without applying foreign text", async t => {
  const [a, b] = await pair(t);
  const before = a.input.value;
  b.edit(0, 0, "unknown");
  const change = b.room.outbox.find(m => m.data.type === "edit").data;
  a.room.emit("pad", change, { from: "another-local-app" });
  assert.equal(a.input.value, before);
  a.room.emit("pad", { ...change, left: 1000000 });
  assert.equal(a.input.value, before);
  assert.equal(a.input.readOnly, true);
  assert.equal(a.room.closed, true);
  a.room.emit("pad", change);
  assert.equal(a.input.value, before);
});

test("VS Code does not truncate an invalid peer clock to a valid 32-bit anchor", async t => {
  const [a, b] = await pair(t);
  a.edit(0, 0, "left");
  b.edit(0, 0, "right");
  const change = p => p.room.outbox.find(m => m.data.type === "edit").data;
  const [sender, recipient] = change(a).first % 2 === 0 ? [a, b] : [b, a];
  const before = recipient.input.value;
  const op = change(sender);
  recipient.room.emit("pad", { ...op, first: op.first - 2 ** 32 });
  assert.equal(recipient.room.closed, true);
  assert.equal(recipient.input.value, before);
});

test("Cursor party bounds reaction bursts and handles resize, departures and cleanup", async () => {
  const { document, room, tasks, undo } = await mount("cursor-party");
  const [overlay, hud] = document.body.children;
  room.emit("cursor", { x: Infinity, y: 0 });
  room.emit("react", { x: 0.3, y: 0.4, emoji: "bogus" });
  assert.equal(overlay.children.length, 0);
  room.emit("cursor", { x: 0, y: 1, color: "unknown", app: { bad: true } });
  assert.equal(overlay.firstChild.children[1].style.background, "#38bdf8");
  room.emit("peers", []);
  assert.equal(overlay.children.length, 0);
  for (let i = 0; i < 100; i++) {
    room.emit("react", { x: 0, y: 1, emoji: "⚡" });
    room.emit("chat", { text: "Y".repeat(500) });
  }
  assert.equal(overlay.children.length, 32);
  assert.equal(overlay.firstChild.style.left, "0px");
  assert.equal(hud["data-last-chat"].length, 280);
  assert.ok(tasks.size < 70);
  undo();
});

test("Fusion handles partial snapshots, untrusted clips and unavailable storage", async () => {
  let emit;
  const { panel, undo } = await mount("discord-obsidian-fusion", ({api}) => {
    api.state = {
      async load() { return { data: { items: [null, {}, { text: "Valid" }] } }; },
      async save() { throw Error("offline"); }, async list() { return []; }
    };
    api.bus = { on(_topic, cb) { emit = cb; } };
  });
  assert.equal(panel["data-feed-count"], "1");
  for (const text of [null, {}, "", "X".repeat(4097)]) emit({ text });
  assert.equal(panel["data-feed-count"], "1");
  for (let i = 0; i < 100; i++) emit({ id: String(i), text: "note " + i });
  assert.equal(panel["data-feed-count"], "20");
  emit({ id: "99", text: "duplicate" });
  assert.equal(panel["data-last-beam"], "note 99");
  panel.children[1].children[2].firstChild.dispatchEvent(new Event("click"));
  await new Promise(resolve => setImmediate(resolve));
  assert.equal(panel["data-error"], "Snapshot unavailable");
  undo();
});

test("Bridge keeps one status after a body swap and disconnects on undo", async () => {
  let observer, disconnected;
  const { document, panel, undo } = await mount("live-api-bridge", ({context}) => {
    context.MutationObserver = class {
      constructor(changed) { observer = changed; }
      observe() {}
      disconnect() { disconnected = true; }
    };
  });
  document.body = new Element();
  observer();
  observer();
  assert.equal(document.body.children.length, 1);
  assert.equal(document.body.firstChild, panel);
  assert.equal(panel.children[1].id, "voodoo-bridge-status");
  undo();
  assert.equal(disconnected, true);
});

test("Obsidian pauses at a file switch and refuses edits inside a surrogate pair", async () => {
  for (const switched of [false, true]) {
    let text = "🏔 note", view;
    const { room, panel, undo } = await mount("obsidian-live-coop", ({context, room}) => {
      const editor = {
        getValue: () => text, getCursor: () => 0, posToOffset: v => v, offsetToPos: v => v,
        replaceRange(insert, start, end) { text = text.slice(0, start) + insert + text.slice(end); }
      };
      view = { file: { path: "a.md" }, editor, containerEl: {
        ownerDocument: context.document, getBoundingClientRect() { return {}; }
      } };
      context.window.app = { workspace: { activeEditor: view }, vault: { adapter: { getBasePath: () => "fixture" } } };
      room.peers = () => [{ id: "guest", app: "code", meta: room.opts.meta }];
    });
    panel.dispatchEvent(new Event("click"));
    const waitFor = async check => {
      const deadline = performance.now() + 3000;
      while (!check()) {
        if (performance.now() > deadline) assert.fail("handshake timed out");
        await new Promise(resolve => setImmediate(resolve));
      }
    };
    await waitFor(() => room.opts);
    room.emit("peers");
    await waitFor(() => room.outbox.length);
    const msg = { from: "guest", to: "self" };
    await room.emit("coop", room.outbox[0].data, msg);
    assert.equal(panel.textContent, "Live · Stop");
    await room.emit("coop", { type: "edit", id: 1, from: 0, end: 2, insert: "🚆" }, msg);
    assert.equal(text, "🚆 note");
    if (switched) view.file = { path: "b.md" };
    await room.emit("coop", { type: "edit", id: 2, from: switched ? 0 : 1, end: 2, insert: "x" }, msg);
    assert.equal(text, "🚆 note");
    assert.equal(room.closed, true);
    undo();
  }
});
