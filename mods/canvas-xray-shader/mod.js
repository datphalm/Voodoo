const owner = "canvas-xray-shader";
const probe = () => globalThis[Symbol.for("voodoo.shader.v1")];
const bar = voodoo.mount(document.createElement("aside"));
bar.dataset.voodooMod = owner;
bar.dataset.mode = "original";
bar.setAttribute("aria-label", "Canvas X-Ray");
const names = ["original", "xray", "crt", "wireframe"];
const labels = ["Original", "X-Ray", "CRT", "Wireframe"];
const paths = [
  "M12 2a10 10 0 1 0 .01 0M12 2v20M8 4v16M5 6v12",
  "M3 8V3h5m8 0h5v5M3 16v5h5m8 0h5v-5M2 12h20M7 9l5-3 5 3M7 15l5 3 5-3",
  "M6 3Q2 3 2 7v9q0 4 4 4h12q4 0 4-4V7q0-4-4-4ZM6 8h12M6 12h12M6 16h12",
  "M12 2 2 8v9l10 5 10-5V8ZM2 8l10 6 10-6m-10 6v8M2 17 12 2l10 15"
];
const status = document.createElement("div");
const counter = document.createElement("strong");
const source = document.createElement("button");
source.type = "button";
source.title = "Next canvas";
status.append(counter,source);
bar.append(status);
const controls = document.createElement("div");
controls.setAttribute("role","group");
controls.setAttribute("aria-label","Canvas pass");
bar.append(controls);
const buttons = names.map((name,i) => {
  const button = document.createElement("button");
  button.type = "button";
  button.dataset.pass = name;
  button.setAttribute("aria-keyshortcuts",String(i));
  button.setAttribute("aria-pressed",String(i===0));
  button.title = labels[i]+" ("+i+")";
  const icon = document.createElementNS("http://www.w3.org/2000/svg","svg");
  icon.setAttribute("viewBox","0 0 24 24");
  icon.setAttribute("aria-hidden","true");
  const path = document.createElementNS(icon.namespaceURI,"path");
  path.setAttribute("d",paths[i]);
  icon.append(path);
  const key = document.createElement("kbd");
  key.textContent = i;
  button.append(icon,labels[i],key);
  controls.append(button);
  voodoo.listen(button,"click",()=>setPass(name));
  return button;
});

const scope = '[data-voodoo-mod="canvas-xray-shader"]';
voodoo.style(`
  ${scope} {
    all:initial; position:fixed; z-index:2147483646; left:50%; bottom:max(16px,4vh);
    translate:-50% 0; display:flex; align-items:center; gap:12px; padding:9px 10px 9px 19px;
    border-radius:20px; border:1px solid #9fc6c73b; background:#0e1a20f5; color:#eff8f6;
    font:500 13px/1.25 "Segoe UI",system-ui,sans-serif; white-space:nowrap; user-select:none;
    box-shadow:0 14px 42px #01060866,inset 0 1px #b3e9f314; -webkit-app-region:no-drag;
  }
  ${scope} * { box-sizing:border-box }
  ${scope} > div:first-child { min-width:98px; border-right:1px solid #46616980; padding-right:16px }
  ${scope} strong { display:block; color:#f8faff; font:600 13px/1.4 "Cascadia Mono",Consolas,monospace; letter-spacing:-.03em }
  ${scope} button { all:unset; cursor:pointer; font:inherit; color:inherit; touch-action:manipulation }
  ${scope} button:focus-visible { outline:2px solid #fff; outline-offset:2px }
  ${scope} button:disabled { cursor:default }
  ${scope} button:not([data-pass]) { display:block; color:#a3b8bc; text-transform:uppercase;
    font:500 10px/1.7 "Cascadia Mono",Consolas,monospace; letter-spacing:.08em }
  ${scope} button:not([data-pass]):enabled:hover { text-decoration:underline }
  ${scope} [role=group] { display:flex; gap:4px }
  ${scope} [data-pass] { display:flex; align-items:center; gap:8px; padding:0 13px; height:44px;
    color:#bdcbce; border-radius:12px; font-weight:600; transition:color .12s,background .12s }
  ${scope} [data-pass]:enabled:hover { background:#213338; color:#fff }
  ${scope} [data-pass][aria-pressed=true]:enabled { color:#162118; background:#b6f873 }
  ${scope} [data-pass]:disabled { opacity:.48 }
  ${scope} svg { width:17px; height:17px; flex:none; stroke:currentColor; fill:none; stroke-width:1.7;
    stroke-linecap:round; stroke-linejoin:round }
  ${scope} kbd { color:inherit; opacity:.62; font:11px/1.5 "Cascadia Mono",Consolas,monospace }
  @media(max-width:760px) {
    ${scope} { padding:8px 9px; flex-direction:column; gap:4px }
    ${scope} > div:first-child { display:flex; align-items:center; gap:15px; border:0; padding:0 }
    ${scope} [data-pass] { flex-direction:column; font-size:11px; gap:4px; justify-content:center;
      width:clamp(62px,20vw,92px); padding:4px 0; height:48px }
    ${scope} kbd { display:none }
  }
  @media(max-height:450px) and (min-width:565px) {
    ${scope} { bottom:8px; flex-direction:row; padding:5px 8px }
    ${scope} [data-pass] { flex-direction:row; width:auto; height:30px; padding:0 8px }
    ${scope} kbd { display:none }
  }
`);

let current, pinned = false;
const number = new Intl.NumberFormat("en-US",{notation:"compact",maximumFractionDigits:1});
function showMode(name) {
  bar.dataset.mode = name;
  for (const button of buttons) button.setAttribute("aria-pressed",String(button.dataset.pass===name));
}
function setPass(name) {
  const api = probe();
  if (!api || (!current && name !== "original")) return;
  if (name===bar.dataset.mode) name="original";
  try {
    if (name==="original") api.undo(owner);
    else api.apply({mod:owner,canvas:current,pass:name});
    showMode(name);
  } catch (err) {
    counter.textContent="Pass failed";
    bar.title=err.message;
  }
}
function refresh(next=false) {
  if (voodoo.signal.aborted) return;
  const api = probe();
  try {
    if (!bar.isConnected) document.body?.append(bar);
    const inventory = api?.inspect(true) ?? [];
    let index=inventory.findIndex(c=>c.id===current);
    if (index<0) pinned=false;
    if (next && index>=0) {
      index=(index+1)%inventory.length;
      pinned=true;
    } else if (index<0 || (!pinned && bar.dataset.mode==="original")) {
      // Prefer WebGL scenes, then the largest 2D canvas over auxiliary widgets.
      let bestArea = -1, hasGL = false;
      for (let i = 0; i < inventory.length; i++) {
        const c = inventory[i];
        const area = (c.width || 0) * (c.height || 0);
        const gl = c.kind !== "2d" && area > 0;
        if ((gl && !hasGL) || (gl === hasGL && area > bestArea)) {
          hasGL = gl;
          bestArea = area;
          index = i;
        }
      }
      if (index < 0) index = 0;
    }
    const chosen=inventory[index];
    if (chosen?.id!==current) {
      if (current) api?.undo(owner);
      current=chosen?.id;
      showMode("original");
    }
    const waiting=!chosen, single=inventory.length<2;
    for (const b of buttons) if (b.disabled!==waiting) b.disabled=waiting;
    if (source.disabled!==single) source.disabled=single;
    const caption=chosen ? chosen.kind+(single ? "" : " · "+(index+1)+"/"+inventory.length) : "Waiting";
    if (source.textContent!==caption) source.textContent=caption;
    const draws=chosen?.draws ?? 0;
    if (bar.dataset.draws!==String(draws)) bar.dataset.draws=String(draws);
    const text=number.format(draws)+" draws";
    if (counter.textContent!==text) counter.textContent=text;
    const title=chosen ? chosen.width+" × "+chosen.height+" · "+draws.toLocaleString("en-US")+" draw calls" : "Waiting for shader instrumentation";
    if (bar.title!==title) bar.title=title;
  } catch (err) {
    counter.textContent="Unavailable";
    bar.title=err.message;
  }
}
voodoo.listen(source,"click",()=>refresh(true));
voodoo.listen(window,"keydown",e=>{
  if (e.defaultPrevented || e.repeat || e.altKey || e.ctrlKey || e.metaKey || e.isComposing || !/^[0-3]$/.test(e.key)) return;
  const target=e.composedPath?.()[0] ?? e.target;
  if (target?.isContentEditable || target?.closest?.("input,textarea,select,[role=textbox]")) return;
  setPass(names[Number(e.key)]);
});
voodoo.onCleanup(()=>probe()?.undo(owner));
voodoo.interval(refresh, 400);
refresh();
