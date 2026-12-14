const id = "voodoo-bridge-status";
if (document.getElementById(id)) throw Error("This page already owns #" + id);

const panel = document.createElement("aside");
panel.dataset.voodooMod = "live-api-bridge";
panel.setAttribute("aria-label", "Workspace bridge");
panel.style.cssText = [
  "all:initial", "position:fixed", "right:18px", "bottom:18px", "z-index:2147483646",
  "display:flex", "align-items:center", "gap:12px", "padding:10px 14px",
  "background:#11282c", "color:#edffff", "border:1px solid #397075",
  "border-radius:8px", "box-shadow:0 4px 16px #001a2033", "pointer-events:none",
  "font:500 14px/1.4 system-ui,sans-serif"
].join(";");

const label = document.createElement("span");
label.style.cssText = "all:initial;color:#83e4c2;font:700 11px/1.4 monospace;letter-spacing:1.2px";
label.textContent = "QA BRIDGE";
const status = document.createElement("span");
status.id = id;
status.setAttribute("role", "status");
status.setAttribute("aria-live", "polite");
status.setAttribute("aria-atomic", "true");
status.style.cssText = "all:unset;max-width:48vw;white-space:nowrap;overflow:hidden;text-overflow:ellipsis";
status.textContent = "Ready";
panel.append(label, status);
voodoo.mount(panel);
// Keep one status in the graph's bounded walk even if a SPA replaces <body>.
const ensurePanel = () => {
  const existing = document.getElementById(id);
  if (document.body && (!existing || existing === status) && panel.parentNode !== document.body) {
    document.body.prepend(panel);
  }
};
document.body.prepend(panel);
const observer = new MutationObserver(ensurePanel);
observer.observe(document.documentElement, { childList: true });
voodoo.onCleanup(() => observer.disconnect());
