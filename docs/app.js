"use strict";

const byID = id => document.getElementById(id);

function tabs(selector, changed) {
  const buttons = [...document.querySelectorAll(selector + " [role=tab]")];
  function select(index, focus) {
    for (const [i, button] of buttons.entries()) {
      button.setAttribute("aria-selected", String(i === index));
      button.tabIndex = i === index ? 0 : -1;
    }
    const active = buttons[index];
    byID(active.getAttribute("aria-controls")).setAttribute("aria-labelledby", active.id);
    changed(index);
    if (focus) active.focus();
  }
  for (const [index, button] of buttons.entries()) {
    button.addEventListener("click", () => select(index, false));
    button.addEventListener("keydown", event => {
      const next = {
        ArrowLeft: (index + buttons.length - 1) % buttons.length,
        ArrowRight: (index + 1) % buttons.length,
        Home: 0, End: buttons.length - 1
      }[event.key];
      if (typeof next !== "number") return;
      event.preventDefault();
      select(next, true);
    });
  }
  select(0, false);
  return select;
}

const layers = [
  byID("layer-info").textContent,
  "React to a bus event, a cell change, or a timer. Each rule checks its predicate and the mod’s declared capabilities before acting.",
  "Query pages, UI Automation controls, and driver state with one selector syntax. Each node keeps its provider’s identity.",
  "Connect to a browser over loopback CDP, inspect a Windows app through UI Automation, or add a driver over VDP v1."
];
const sheets = document.querySelectorAll(".sheet");
const labels = document.querySelectorAll(".svg-labels text");
const selectLayer = tabs(".layer-tabs", index => {
  sheets.forEach((sheet, i) => {
    sheet.classList.toggle("active", i === index);
    labels[i].classList.toggle("active", i === index);
  });
  byID("layer-info").textContent = layers[index];
});
sheets.forEach(sheet => {
  sheet.addEventListener("click", () => selectLayer(Number(sheet.dataset.sheet), false));
});

const setup = [
  {text: byID("snippet").textContent, note: byID("setup-note").textContent, shell: "PowerShell"},
  {
    text: JSON.stringify({mcpServers: {voodoo: {command: "C:\\dev\\voodoo\\voodoo.exe", args: ["mcp"]}}}, null, 2),
    note: "After building Voodoo, set the absolute binary path in your client’s MCP configuration. Restart the client and try doctor_report.",
    shell: "mcp.json"
  }
];
tabs(".switch", index => {
  const selected = setup[index];
  byID("snippet").textContent = selected.text;
  byID("setup-note").textContent = selected.note;
  byID("shell").textContent = selected.shell;
});

// Only the budget is part of a rule. The sample value belongs to a single event.
const template = byID("manifest").textContent;
function preview() {
  const value = byID("sample").valueAsNumber;
  const budget = byID("budget").valueAsNumber;
  const pass = value >= budget;
  byID("sample-output").textContent = value + " ms";
  byID("budget-output").textContent = budget + " ms";
  byID("threshold").textContent = budget;
  byID("manifest").textContent = template.replace(">= 16", ">= " + budget);
  byID("result").textContent = pass ? "Pass · " + value + " ms" : "Blocked · below budget";
  document.querySelector(".wiring").classList.toggle("blocked", !pass);
}
for (const id of ["sample", "budget"]) byID(id).addEventListener("input", preview);
preview();

for (const button of document.querySelectorAll(".copy")) {
  const label = button.textContent;
  let timer;
  button.addEventListener("click", async () => {
    const name = button.dataset.demo;
    const text = name ? "pwsh -NoProfile -File .\\scripts\\demos\\demo-" + name + ".ps1 -Voodoo .\\voodoo.exe" : byID(button.dataset.copy).textContent;
    clearTimeout(timer);
    const manual = byID("manual-copy");
    manual.hidden = true;
    byID("copy-message").textContent = "";
    try {
      await navigator.clipboard.writeText(text);
      button.textContent = "Copied";
    } catch {
      if (name) {
        byID("copy-message").textContent = "Select this command and copy it to your terminal.";
        manual.textContent = text;
        manual.hidden = false;
        manual.scrollIntoView({block: "nearest"});
      } else if (button.dataset.copy === "manifest") {
        document.querySelector(".workbench details").open = true;
      }
      const range = document.createRange();
      range.selectNodeContents(name ? manual : byID(button.dataset.copy));
      const selection = window.getSelection();
      selection.removeAllRanges();
      selection.addRange(range);
      button.textContent = "Selected · copy manually";
    }
    timer = setTimeout(() => { button.textContent = label; }, 2200);
  });
}
