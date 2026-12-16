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

function ruleSettings(search) {
  const query = new URLSearchParams(search);
  const settings = {};
  for (const name of ["sample", "budget"]) {
    const values = query.getAll(name);
    if (values.length === 1 && /^[1-9][0-9]?$/.test(values[0]) && Number(values[0]) <= 64) {
      settings[name] = Number(values[0]);
    }
  }
  return settings;
}

function shareBase(page) {
  // Rebuild from just the public origin and pathname. Offline paths stay local.
  return ["https:", "http:"].includes(page.protocol) ? page.origin + page.pathname : null;
}

function ruleExample(base, sample, budget) {
  const command = "go run ./cmd/voodoo demo --sample " + sample + " --budget " + budget;
  const link = base ? base + "?sample=" + sample + "&budget=" + budget + "#studio" : null;
  return {command, link};
}

function setupNarration(figure) {
  const film = figure.querySelector("video");
  const languages = figure.querySelectorAll(".languages a");
  const englishLabel = film.getAttribute("aria-label");
  for (const link of languages) {
    link.addEventListener("click", event => {
      if (event.button || event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
      event.preventDefault();
      if (link.hasAttribute("aria-current")) return;
      const time = film.ended ? 0 : film.currentTime;
      const playing = !film.paused;
      const rate = film.playbackRate;
      for (const item of languages) item.removeAttribute("aria-current");
      link.setAttribute("aria-current", "true");
      film.lang = link.lang;
      film.setAttribute("aria-label", link.lang === "vi" ?
        "Video Shelf với lời đọc và phụ đề tiếng Việt" :
        englishLabel);
      film.src = link.href;
      // After a paused seek, show the new captioned frame without requiring
      // another press of Play. An unwatched film still loads on demand.
      film.preload = time > 0 ? "auto" : "none";
      // Both cuts have the same timeline. Seeking before metadata sets the
      // default playback position, including when opened directly from disk.
      film.currentTime = time;
      film.playbackRate = rate;
      if (playing) film.play().catch(() => { /* Native controls remain available. */ });
    });
  }
}

function setupFilms() {
  for (const figure of document.querySelectorAll(".film")) setupNarration(figure);
  const players = document.querySelectorAll("video");
  for (const player of players) {
    player.addEventListener("play", () => {
      for (const other of players) {
        if (other !== player && !other.paused) other.pause();
      }
    });
  }
}

function drawingCommand(pixels) {
  if (!/^[.#]{49}$/.test(pixels) || pixels.length !== 49 || !pixels.includes("#")) return "";
  return "draw\n" + pixels.match(/.{7}/g).join("\n");
}

function setupScene() {
  const board = byID("pixel-board");
  const views = [...document.querySelectorAll("#views button")];
  const frames = [...document.querySelectorAll(".stage img")];
  const caption = byID("scene-description");
  const actions = byID("pixel-actions");
  const messages = [
    caption.textContent,
    "Wireframe capture. Follow the rails through the buildings.",
    "Point cloud capture. The mod samples 60,000 points from the city’s triangles.",
    "Heart capture. The mod moves those same points into a beating heart."
  ];
  const initial = [".......", ".#...#.", ".#...#.", ".......", "#.....#", ".#...#.", "..###.."].join("");
  let pixels = initial;
  function update() {
    const command = drawingCommand(pixels);
    byID("copy-drawing").disabled = !command;
    byID("drawing").textContent = command;
    byID("drawing").hidden = true;
    caption.textContent = command ?
      "Drawing editor · Click a cell, then copy the pattern to Notepad. This preview runs offline." :
      "Turn on at least one cell to copy a drawing.";
    [...board.children].forEach((cell, i) => cell.setAttribute("aria-pressed", String(pixels[i] === "#")));
  }
  for (let i = 0; i < 49; i++) {
    const cell = document.createElement("button");
    cell.type = "button";
    cell.setAttribute("aria-label", "Row " + (1 + Math.floor(i / 7)) + ", column " + (1 + i % 7));
    cell.tabIndex = i === 0 ? 0 : -1;
    cell.addEventListener("keydown", event => {
      const step = {ArrowUp: -7, ArrowDown: 7, ArrowLeft: -1, ArrowRight: 1}[event.key];
      if (typeof step !== "number") return;
      event.preventDefault();
      board.children[(i + step + 49) % 49].focus();
    });
    cell.addEventListener("focus", () => {
      for (const item of board.children) item.tabIndex = item === cell ? 0 : -1;
    });
    cell.addEventListener("click", () => {
      pixels = pixels.slice(0, i) + (pixels[i] === "#" ? "." : "#") + pixels.slice(i + 1);
      update();
    });
    board.appendChild(cell);
  }
  byID("reset-drawing").addEventListener("click", () => { pixels = initial; update(); });
  views.forEach((button, index) => button.addEventListener("click", () => {
    views.forEach((view, i) => view.setAttribute("aria-pressed", String(i === index)));
    frames.forEach((frame, i) => { frame.hidden = i !== index; });
    actions.hidden = board.hidden = index !== frames.length;
    if (board.hidden) caption.textContent = messages[index];
    else update();
  }));
}

function startPage() {
  setupScene();
  setupFilms();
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
    {text: byID("snippet").textContent, note: byID("setup-note").textContent, shell: "Python + Go"},
    {
      text: "go run ./cmd/voodoo demo",
      note: "Use Go 1.27 to test a 24 ms frame against a 16 ms budget in memory. Try a different threshold in the builder below.",
      shell: "Go only"
    },
    {
      text: "voodoo demo\nvoodoo doctor",
      note: "With voodoo on PATH, test a rule and check local prerequisites. Live desktop demos require the source files and Windows.",
      shell: "Installed CLI"
    },
    {
      text: JSON.stringify({mcpServers: {voodoo: {command: "voodoo", args: ["mcp"]}}}, null, 2),
      note: "Install voodoo on your client’s PATH or replace the command with the absolute path to your build. Restart the client and try doctor_report.",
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
  const base = shareBase(location);
  if (base) {
    byID("share-rule").textContent = "Copy link";
    byID("share-note").textContent = "Share a link to these two slider values. It opens the builder without running a command.";
  }
  function preview() {
    const value = byID("sample").valueAsNumber;
    const budget = byID("budget").valueAsNumber;
    const pass = value >= budget;
    byID("sample-output").textContent = value + " ms";
    byID("budget-output").textContent = budget + " ms";
    byID("threshold").textContent = budget;
    byID("manifest").textContent = template.replace(">= 16", ">= " + budget);
    const {command, link} = ruleExample(base, value, budget);
    byID("reproduce").textContent = command + " --out frame-budget";
    byID("share-value").textContent = link || command;
    byID("share-value").hidden = true;
    byID("result").textContent = pass ? "Pass · " + value + " ms" : "Blocked · below budget";
    document.querySelector(".wiring").classList.toggle("blocked", !pass);
  }
  for (const [name, value] of Object.entries(ruleSettings(location.search))) {
    byID(name).value = value;
  }
  for (const id of ["sample", "budget"]) byID(id).addEventListener("input", preview);
  preview();

  for (const button of document.querySelectorAll(".copy")) {
    const label = button.textContent;
    let timer;
    button.addEventListener("click", async () => {
      const source = byID(button.dataset.copy);
      const text = source.textContent;
      clearTimeout(timer);
      try {
        await navigator.clipboard.writeText(text);
        button.textContent = "Copied";
      } catch {
        source.hidden = false;
        const details = source.closest("details");
        if (details) details.open = true;
        const range = document.createRange();
        range.selectNodeContents(source);
        const selection = window.getSelection();
        selection.removeAllRanges();
        selection.addRange(range);
        source.scrollIntoView({block: "nearest"});
        button.textContent = "Selected · copy manually";
      }
      timer = setTimeout(() => { button.textContent = label; }, 2200);
    });
  }
}

if (typeof module !== "undefined") module.exports = {ruleSettings, shareBase, ruleExample, drawingCommand};
else startPage();

// A still remains available without JavaScript and with reduced motion.
function windowPreview(id) {
  const shot = document.getElementById(id + "-shot");
  const control = document.getElementById(id + "-motion");
  if (!shot || !control) return;
  const still = shot.getAttribute("src");
  const reduce = window.matchMedia("(prefers-reduced-motion: reduce)");
  let playing = false;
  function preview(play) {
    playing = play;
    shot.src = play ? "media/" + id + ".webp" : still;
    control.textContent = play ? "Stop preview" : "Play preview";
    control.setAttribute("aria-label", control.textContent + " for " + (id === "rift" ? "Rift" : "Gravity"));
  }
  preview(!reduce.matches);
  control.hidden = false;
  control.addEventListener("click", () => preview(!playing));
  reduce.addEventListener("change", () => preview(!reduce.matches));
}

if (typeof document !== "undefined") {
  windowPreview("rift");
  windowPreview("gravity");
}
