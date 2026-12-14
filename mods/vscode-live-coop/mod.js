// Only the disposable scratchpad is shared. Never sample the underlying editor.
if (location.protocol !== "vscode-file:" || location.hostname !== "vscode-app" ||
    !location.pathname.endsWith("/workbench.html")) throw Error("Select the VS Code desktop workbench");
const key = "vscode-live-coop";
if (document.getElementById(key)) throw Error("Co-op is already mounted");
const previous = document.activeElement;
const panel = voodoo.mount(document.createElement("section"));
panel.dataset.voodooMod = panel.id = key;
panel.setAttribute("aria-label", "Shared scratchpad");
document.body.prepend(panel);
function element(parent, tag, text = "") {
  const el = document.createElement(tag);
  el.textContent = text;
  parent.append(el);
  return el;
}
const bar = element(panel, "header");
element(bar, "strong", "PAIR   /   Scratchpad");
const status = element(bar, "span", "Waiting for peer");
status.id = "voodoo-pair-status";
status.setAttribute("role", "status");
const viewport = element(panel, "div");
const input = element(viewport, "textarea");
input.wrap = "off";
input.spellcheck = false;
input.readOnly = true;
input.maxLength = 4096;
input.setAttribute("aria-label", "Shared scratchpad, temporary");
const mirror = element(viewport, "pre");
mirror.setAttribute("aria-hidden", "true");
const prefix = element(mirror, "span");
const marker = element(mirror, "i");
const caret = element(viewport, "b", "Peer");
caret.hidden = true;
caret.setAttribute("aria-hidden", "true");
element(panel, "footer", "Shared with one peer • Local relay • Copy before the demo ends");
voodoo.style(`
  #vscode-live-coop {
    position:fixed; inset:12vh 5vw auto; z-index:2147483645; -webkit-app-region:no-drag;
    display:grid; grid-template-rows:auto minmax(0, 1fr) auto; height:min(72vh, 620px);
    background:var(--vscode-editor-background,#191b20); color:var(--vscode-editor-foreground,#ededed);
    font:13px/1.5 system-ui; border:1px solid var(--vscode-focusBorder,#7897bd);
    box-shadow:0 16px 52px #0005;
  }
  #vscode-live-coop header, #vscode-live-coop footer {
    padding:10px 16px; display:flex; justify-content:space-between; flex-wrap:wrap;
    gap:8px; background:var(--vscode-editorGroupHeader-tabsBackground,#292c32);
  }
  #vscode-live-coop footer { font-size:12px }
  #vscode-live-coop > div { position:relative; overflow:hidden }
  #vscode-live-coop textarea, #vscode-live-coop pre {
    position:absolute; inset:0; margin:0; box-sizing:border-box; border:0; padding:30px 16px;
    font:16px/24px Consolas,monospace; font-variant-ligatures:none; white-space:pre;
    tab-size:2; direction:ltr; text-align:left; letter-spacing:normal;
    width:100%; height:100%; color:inherit; background:transparent; resize:none; overflow:auto;
  }
  #vscode-live-coop textarea { user-select:text; outline-offset:-2px }
  #vscode-live-coop pre { visibility:hidden; pointer-events:none; overflow:visible }
  #vscode-live-coop i { display:inline-block; width:0; height:24px; vertical-align:top }
  #vscode-live-coop b { position:absolute; pointer-events:none; padding:1px 5px; color:#172018;
    background:#92e4ae; font:600 11px/16px system-ui; transform:translateY(-100%) }
  #vscode-live-coop b:after { content:""; position:absolute; top:100%; left:0;
    height:24px; width:2px; background:#50c57c }
`);

// Replicated growable array. A run is identified by its first Lamport clock
// and author bit. Deleted anchors remain addressable until this demo ends.
// Concurrent inserts at the same anchor are ordered identically on both sides.
const nodes = new Map([[0, { children: [] }]]);
let clock = 0;
function splice({ left, remove, text, first }) {
  for (const id of remove) nodes.get(id).deleted = true;
  let parent = nodes.get(left);
  for (const char of text) {
    const id = first;
    first += 2;
    clock = Math.max(clock, id >> 1);
    parent.children.push(id);
    parent.children.sort((a, b) => a - b);
    parent = { char, children: [] };
    nodes.set(id, parent);
  }
  const ids = [0], offsets = new Map([[0, 0]]);
  const pending = nodes.get(0).children.slice();
  let value = "";
  while (pending.length) {
    const id = pending.pop(), node = nodes.get(id);
    if (!node.deleted) {
      value += node.char;
      ids[value.length] = id;
    }
    offsets.set(id, value.length);
    pending.push(...node.children);
  }
  return { value, ids, offsets };
}
let view = splice({ left: 0, remove: [], text: "function greet(name) {\n  return 'Hello, ' + name;\n}\n", first: 2 });
input.value = view.value;

const room = voodoo.room(key);
const me = crypto.randomUUID();
let peer, author, remoteClock = clock, incoming = 0, outgoing = 0, lastSeen = performance.now();
let stopped = false, composing = false, sentCursor, peerCursor;
const deferred = [];
function stop(reason) {
  if (stopped) return;
  stopped = true;
  input.readOnly = caret.hidden = true;
  status.textContent = reason;
  deferred.length = 0;
  room.close();
}
voodoo.onCleanup(() => {
  stop("Closed");
  if (document.activeElement === input && previous?.isConnected) previous.focus({ preventScroll: true });
});
function send(type, fields) {
  if (stopped) return;
  if (!room.send({ type, from: me, to: peer, ...fields }, { event: "pad" })) stop("Disconnected");
}
function draw() {
  const pos = view.offsets.get(peerCursor);
  caret.hidden = stopped || pos === undefined;
  if (caret.hidden) return;
  prefix.textContent = view.value.slice(0, pos);
  const x = marker.offsetLeft - input.scrollLeft;
  const y = marker.offsetTop - input.scrollTop;
  caret.style.left = x + "px";
  caret.style.top = y + "px";
  caret.hidden = x < 0 || y < 0 || x >= input.clientWidth || y >= input.clientHeight;
}
function cursor() {
  if (!peer || composing || stopped) return;
  const id = view.ids[input.selectionDirection === "backward" ? input.selectionStart : input.selectionEnd];
  if (id !== undefined && id !== sentCursor) send("cursor", { id: sentCursor = id });
}
function edit() {
  if (stopped || !peer || composing) return;
  const a = view.value, b = input.value;
  if (a === b) return;
  let start = 0, end = a.length, tail = b.length;
  while (start < end && a[start] === b[start]) start++;
  if (view.ids[start] === undefined) start--; // Never split a surrogate pair.
  while (end > start && tail > start && a[end - 1] === b[tail - 1]) { end--; tail--; }
  if (view.ids[end] === undefined) { end++; tail++; }
  const text = b.slice(start, tail);
  if (b.length > input.maxLength || !text.isWellFormed() || nodes.size + text.length > 32768) return stop("Limit reached • Copy your work");
  const op = { seq: ++outgoing, first: 2 * (clock + 1) + author, left: view.ids[start],
    remove: view.ids.slice(start + 1, end + 1).filter(Boolean), text };
  view = splice(op);
  send("edit", op);
  draw();
  cursor();
}
function receive(d) {
  if (d.type === "cursor") {
    if (nodes.has(d.id)) { peerCursor = d.id; draw(); }
    return;
  }
  if (d.type !== "edit") return;
  if (d.seq !== incoming + 1 || !Number.isSafeInteger(d.first) || d.first > 65536 ||
      d.first % 2 !== 1 - author || (d.first >> 1) <= remoteClock || !nodes.has(d.left) ||
      !Array.isArray(d.remove) || d.remove.length > input.maxLength || !d.remove.every(id => id && nodes.has(id)) ||
      typeof d.text !== "string" || d.text.length > input.maxLength || d.text.includes("\r") ||
      !d.text.isWellFormed() || nodes.size + d.text.length > 32768) return stop("Out of sync • Copy your work");
  const { selectionStart, selectionEnd, selectionDirection, scrollTop, scrollLeft } = input;
  const start = view.ids[selectionStart], end = view.ids[selectionEnd];
  if (d.text) remoteClock = (d.first >> 1) + Array.from(d.text).length - 1;
  incoming++;
  view = splice(d);
  input.value = view.value;
  input.setSelectionRange(view.offsets.get(start), view.offsets.get(end), selectionDirection);
  input.scrollTop = scrollTop;
  input.scrollLeft = scrollLeft;
  if (view.value.length > input.maxLength) return stop("Limit reached • Copy your work");
  draw();
}
room.on("pad", (d, msg) => {
  if (stopped || !msg?.from?.startsWith("vr_") || typeof d?.from !== "string" ||
      !/^[a-f0-9-]{36}$/.test(d.from) || d.from === me || (d.to && d.to !== me)) return;
  if (peer && peer !== d.from) return stop("Unexpected peer");
  if (d.type === "hello" || d.type === "welcome") {
    if (!peer) {
      peer = d.from;
      author = me < peer ? 0 : 1;
      status.textContent = "Live";
      input.readOnly = false;
    }
    if (d.type === "hello") send("welcome");
    cursor();
  } else if (peer && d.to === me) {
    if (composing) {
      if (deferred.length >= 128) return stop("Peer busy • Copy your work");
      deferred.push(d);
    } else receive(d);
  } else return;
  lastSeen = performance.now();
});
room.on("close", () => stop("Disconnected"));
room.ready.then(() => send("hello"));
voodoo.interval(() => {
  if (performance.now() - lastSeen > 20000) return stop("Peer timed out");
  send(peer ? "ping" : "hello");
}, 1500);
voodoo.listen(input, "compositionstart", () => { composing = true; });
voodoo.listen(input, "compositionend", () => {
  composing = false;
  edit();
  while (!stopped && deferred.length) receive(deferred.shift());
});
voodoo.listen(input, "input", edit);
voodoo.listen(input, "keydown", e => e.stopPropagation());
for (const event of ["keyup", "mouseup", "select", "focus"]) voodoo.listen(input, event, cursor);
voodoo.listen(input, "scroll", draw);
voodoo.listen(window, "resize", draw);
