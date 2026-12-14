const NativeDate = window.Date;
const slot = "time-sandbox";
const panel = voodoo.mount(document.createElement("section"));
panel.dataset.voodooMod = slot;
panel.setAttribute("aria-label", "Time sandbox");
voodoo.style(`
  [data-voodoo-mod="time-sandbox"] {
    all: initial; position:fixed; z-index:2147483646; bottom:24px; right:24px;
    padding:16px; width:238px; border-radius:18px; background:#101b27;
    color:#edf5fa; box-shadow:0 12px 30px #06101942; border:1px solid #40505a;
    font:13px/1.45 system-ui,sans-serif; font-variant-numeric:tabular-nums;
  }
  [data-voodoo-mod="time-sandbox"] header { display:flex; justify-content:space-between; align-items:center }
  [data-voodoo-mod="time-sandbox"] strong { color:#86e4cd; font:600 11px system-ui; letter-spacing:.12em }
  [data-voodoo-mod="time-sandbox"] time { display:block; font:500 32px/1.5 ui-monospace,monospace; color:#fff }
  [data-voodoo-mod="time-sandbox"] input { width:100%; accent-color:#86e4cd; margin:12px 0 6px }
  [data-voodoo-mod="time-sandbox"] button { font:inherit; color:#defaf4; padding:4px 9px; background:#243745; border:0; border-radius:8px; cursor:pointer }
  [data-voodoo-mod="time-sandbox"] button:hover { background:#355362 }
  [data-voodoo-mod="time-sandbox"] footer { display:flex; justify-content:space-between; align-items:center; color:#a2b9c5 }
`);
function put(tag, text, parent = panel) {
  const el = document.createElement(tag);
  el.textContent = text;
  parent.appendChild(el);
  return el;
}
const heading = put("header", "");
put("strong", "TIME SANDBOX", heading);
const reset = put("button", "Reset", heading);
const clock = put("time", "");
const day = put("div", "");
const slider = put("input", "");
slider.type = "range";
slider.min = "-1440";
slider.max = "1440";
slider.step = "15";
slider.value = "0";
slider.setAttribute("aria-label", "Clock offset in minutes");
const foot = put("footer", "");
const offset = put("span", "Local time", foot);
const api = put("button", "Check API", foot);
const localAPI = location.hostname === "127.0.0.1" && location.protocol === "http:";
api.hidden = !localAPI;
let generation = 0;
let minutes = 0;
let touched = false;
function now() { return NativeDate.now() + minutes * 60000; }
voodoo.patch(window, "Date", Original => new Proxy(Original, {
  construct(target, args, ctor) { return Reflect.construct(target, args.length ? args : [now()], ctor); },
  apply() { return new Original(now()).toString(); },
  get(target, key, receiver) { return key === "now" ? now : Reflect.get(target, key, receiver); }
}));
function render() {
  if (voodoo.signal.aborted) return;
  if (!panel.isConnected) document.body?.append(panel);
  const date = new NativeDate(now());
  clock.dateTime = date.toISOString();
  clock.textContent = date.toTimeString().slice(0, 8);
  day.textContent = date.toLocaleDateString(undefined, { weekday: "long", month: "long", day: "numeric" });
  offset.textContent = minutes ? (minutes > 0 ? "+" : "−") + Math.abs(minutes / 60) + " h" : "Local time";
}
function change() {
  generation++;
  touched = true;
  minutes = Number(slider.value);
  api.textContent = "Check API";
  render();
}
voodoo.listen(slider, "input", change);
voodoo.listen(slider, "change", () => voodoo.state.save(slot, minutes).catch(() => {}));
voodoo.listen(reset, "click", () => {
  slider.value = "0";
  change();
  voodoo.state.delete(slot).catch(() => {});
});
voodoo.listen(api, "click", async () => {
  if (!localAPI) return;
  const request = ++generation;
  let text = "Unavailable";
  try {
    const url = location.origin + "/api/time?offset=" + minutes * 60;
    const reply = await fetch(url, { signal: voodoo.signal, redirect: "error" });
    if (reply.ok) {
      const date = new NativeDate((await reply.json()).utc);
      if (Number.isFinite(date.getTime())) text = "API " + date.toTimeString().slice(0, 8);
    }
  } catch { /* A denied request leaves the local clock usable. */ }
  if (request === generation && !voodoo.signal.aborted) api.textContent = text;
});
voodoo.state.load(slot).then(value => {
  if (Number.isInteger(value) && Math.abs(value) <= 1440 && !touched && !voodoo.signal.aborted) {
    generation++;
    slider.value = String(value);
    minutes = Number(slider.value);
    render();
  }
}).catch(() => {});
voodoo.listen(document, "visibilitychange", render);
voodoo.interval(render, 500);
render();
