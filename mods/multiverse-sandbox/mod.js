const key = "voodoo.multiverse.service";
if (!["localhost", "127.0.0.1", "[::1]"].includes(location.hostname)) {
  throw Error("Open a loopback test page for Multiverse Sandbox.");
}
if ("__voodooParcel" in window || localStorage.getItem(key) !== null) {
  throw Error("This tab already has parcel state.");
}
const card = voodoo.mount(document.createElement("aside"));
card.dataset.voodooMod = "multiverse-sandbox";
card.setAttribute("aria-label", "Delivery quote sandbox");
voodoo.style(`
  [data-voodoo-mod="multiverse-sandbox"] {
    all: initial; position: fixed; bottom: 24px; right: 24px; z-index: 2147483646;
    width: 260px; padding: 18px; border: 1px solid #405469; border-radius: 14px;
    background: #111e2d; color: #eff5fc; box-shadow: 0 12px 30px #06101940;
    font: 14px/1.5 system-ui, sans-serif; font-variant-numeric: tabular-nums;
  }
  [data-voodoo-mod="multiverse-sandbox"] small { color: #8be9c5; letter-spacing: .12em; font-weight: 650 }
  [data-voodoo-mod="multiverse-sandbox"] strong { display: block; margin: 10px 0; font-size: 26px }
  [data-voodoo-mod="multiverse-sandbox"] button {
    float: right; font: inherit; font-size: 12px; color: #ebf4ff; cursor: pointer;
    background: #28405a; border: 0; padding: 3px 8px; border-radius: 6px;
  }
  [data-voodoo-mod="multiverse-sandbox"] button:hover { background: #375777 }
`);
const clear = document.createElement("button");
clear.type = "button";
clear.textContent = "Clear quote";
const title = document.createElement("small");
title.textContent = "PARCEL / REPLAY";
const price = document.createElement("strong");
price.setAttribute("aria-live", "polite");
const detail = document.createElement("span");
card.append(clear, title, price, detail);

let previous;
function render() {
  const quote = window.__voodooParcel;
  const service = localStorage.getItem(key);
  previous = quote;
  clear.hidden = !quote;
  price.textContent = quote ? "$" + (quote.cents / 100).toFixed(2) : "No quote";
  detail.textContent = quote ? (service === "ground" ? "Ground" : "Express") + " · " + quote.days + " days" : "Choose a branch with a saved quote.";
}
voodoo.listen(card, "voodoo:quote", ({ detail: quote }) => {
  if (!quote || !["ground", "express"].includes(quote.service) ||
      !Number.isSafeInteger(quote.cents) || quote.cents < 0 ||
      !Number.isSafeInteger(quote.days) || quote.days < 1) return;
  localStorage.setItem(key, quote.service);
  window.__voodooParcel = { cents: quote.cents, days: quote.days };
  render();
});
voodoo.listen(clear, "click", () => {
  localStorage.removeItem(key);
  delete window.__voodooParcel;
  render();
});
// Restoring a descriptor in this tab fires no storage event.
voodoo.interval(() => { if (previous !== window.__voodooParcel) render(); }, 300);
render();
