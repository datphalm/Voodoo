"use strict";

const release = "https://github.com/datphalm/Voodoo/releases/latest/download/";
const fixtures = {
  "gfx-dx12": "DirectX 12, WARP and d3dcompiler_47.dll. The renderer waits for the GPU fence and reads the offscreen texture.",
  "gfx-dx11": "DirectX 11 and WARP. The renderer copies the frame to a staging texture before presenting it.",
  "gfx-opengl": "OpenGL 3.3 with a WGL core context. The renderer swaps fragment programs and reads back the framebuffer.",
  "gfx-vulkan": "Vulkan device and glslc. The offscreen renderer uses a process-local layer and reads the image back after each change.",
  "vm-jvm": "JDK 17 with JAVA_HOME set. A startup agent locates the fixture’s Player instance and checks its identity through JNI.",
  "vm-python": "64-bit CPython 3.14 with development headers. The fixture accesses a live Player attribute while holding the GIL.",
  "vm-dotnet": "CoreCLR 8 or 10 and the .NET Framework 4 x64 C# compiler. The fixture reads and writes the field through reflection.",
  "vm-unreal": "A self-built C++ fixture checks a reduced Unreal property layout. It works only with the declared test objects.",
  "vm-unity": "A self-built C++ fixture mirrors writes across reduced Mono and IL2CPP layouts. It works only with the declared test objects.",
  native: "The self-built native fixture changes one declared score field. The driver owns the child until replay finishes.",
  net: "UCRT64 OpenSSL 3 development files. The recipe changes four pinned TLS echoes over HTTP/1.1 and WebSockets on 127.0.0.1. Undo applies to future messages."
};

function replay(key) {
  if (!Object.hasOwn(fixtures, key)) throw new RangeError("Unknown fixture");
  const [driver, backend] = key.split("-");
  const build = "& ./drivers/" + driver + "/build.ps1" + (backend ? " -Backend " + backend : "");
  const run = "go run -mod=readonly ./examples/drivers/demo -replay " + key.replace("-", " ");
  const measurement = driver === "gfx" ? "Pixel · red → green → red"
    : driver === "net" ? "Echo · hello → hello from VDP → hello"
    : "Score · 100 → 325 → 100";
  return {command: build + "\n" + run, measurement, requirement: fixtures[key]};
}

function recipes() {
  const list = byId("fixture");
  function update() {
    const {command, measurement, requirement} = replay(list.value);
    byId("recipe").textContent = command;
    byId("measurement").textContent = measurement;
    byId("requirement").textContent = requirement;
  }
  list.onchange = update;
  update();
}
const flows = {
  wish: [
    ["Pick one event", "Download the sample Causal Trace into an empty directory. Event 1 has a matching hint for a local bus publication.", 'demo.ready    {"count":1}'],
    ["Compile the hint", "In that directory, compile the event into a fresh package. The compiler checks that the recorded event and replay hint agree.", "voodoo wish compile --from-trace trace.json --event 1 --out replay-mod"],
    ["Check the lock", "Inspect mod.toml and its SHA-256 entry in voodoo.lock. Verify the package offline. A matching hash checks content. You still need to trust the source.", "voodoo verify replay-mod"],
    ["Replay without a model", "The rule publishes the event on apply. This is the 0-token part. Running voodoo wish verify also publishes it. A sent event cannot be recalled.", '[rules.apply]\ntrigger = "apply"\naction = "bus.publish"']
  ],
  wal: [
    ["Record a claim", "Before a tracked mutation, voodoo writes a receipt and syncs the journal to disk. Here the session already has a pending edit.", "01   claim     original label\n02   claim     original color"],
    ["Check the journal", "After an interruption, recovery checks records for corruption with CRC32 and authenticates the entry bytes with HMAC-SHA256.", "CRC32         record integrity\nHMAC          local key"],
    ["Unwind in reverse", "After normal cleanup, recovery tries pending receipts newest first. It can refuse to overwrite a newer edit or restore an unreachable target.", "02   restore   original color\n01   restore   original label"],
    ["Review the report", "Recovery applies across sessions. Check reported failures before retrying. Unresolved claims can remain pending. External side effects are outside this log.", "voodoo undo --recover"]
  ]
};

function setup(system, mode, path) {
  const win = system === "win";
  switch (mode) {
    case "source":
      return [
        win ? "$env:CGO_ENABLED = '0'\ngo build -o voodoo.exe ./cmd/voodoo\n.\\voodoo.exe doctor"
          : "CGO_ENABLED=0 go build -o voodoo ./cmd/voodoo\n./voodoo doctor",
        "From the repository root in " + (win ? "PowerShell" : "a shell") + ". Read the doctor report for missing prerequisites."
      ];
    case "release":
      return [
        win ? "Invoke-WebRequest " + release + "install.ps1 -OutFile install.ps1\n.\\install.ps1"
          : "curl -fL " + release + "install.sh -o install.sh\nsh install.sh",
        "Use only after a release includes the installer and archives. Run the first line, inspect the script, then run the second. " +
          (win ? "Use PowerShell on Windows x64." : "Add $HOME/.local/bin to PATH if needed.")
      ];
    case "cli":
      return [
        "voodoo doctor --json\nvoodoo init pulse\nvoodoo verify pulse",
        "With voodoo on PATH, create a new pulse directory and check its package without attaching to an app."
      ];
    case "mcp":
      return [
        JSON.stringify({mcpServers: {voodoo: {command: path.trim() || "voodoo", args: ["mcp"]}}}, null, 2),
        "For clients using mcpServers. If voodoo is outside the client’s PATH, enter the absolute path to " +
          (win ? "voodoo.exe." : "voodoo.") + " Restart the client and request doctor_report."
      ];
  }
}

const byId = id => document.getElementById(id);
const svg = name => document.createElementNS("http://www.w3.org/2000/svg", name);

function choice(attribute, update) {
  const buttons = document.querySelectorAll("[data-" + attribute + "]");
  for (const button of buttons) {
    button.onclick = () => {
      for (const item of buttons) item.setAttribute("aria-pressed", String(item === button));
      update(button.dataset[attribute]);
    };
  }
}

function installer() {
  const os = byId("system"), path = byId("path");
  const platform = navigator.userAgentData?.platform || navigator.platform || "";
  os.value = /win/i.test(platform) ? "win" : /mac/i.test(platform) ? "mac" : "linux";
  let mode = "source";
  function update() {
    const [text, hint] = setup(os.value, mode, path.value);
    byId("path-label").hidden = mode !== "mcp";
    byId("snippet").textContent = text;
    byId("hint").textContent = hint;
  }
  os.onchange = path.oninput = update;
  choice("mode", value => { mode = value; update(); });
  update();
}

function walkthrough() {
  let flow = "wish", i = 0;
  const prev = byId("prev"), next = byId("next");
  function update() {
    const steps = flows[flow];
    const [title, detail, example] = steps[i];
    byId("step").textContent = (flow === "wish" ? "Wish" : "WAL") + "   /   0" + (i + 1) + " of 0" + steps.length;
    byId("action").textContent = title;
    byId("detail").textContent = detail;
    byId("example").textContent = example;
    byId("related").hidden = flow !== "wish";
    prev.disabled = i === 0;
    next.textContent = i === steps.length - 1 ? "Restart ↺" : "Next →";
  }
  prev.onclick = () => { i = Math.max(0, i - 1); update(); };
  next.onclick = () => { i = (i + 1) % flows[flow].length; update(); };
  choice("flow", value => { flow = value; i = 0; update(); });
  update();
}

// Isometric section through a surface pulled up by one pin.
function surface() {
  const lines = Array.from({length: 37}, (_, i) => {
    const path = svg("path");
    if (i === 18) path.setAttribute("class", "trace");
    byId("cloth").append(path);
    return path;
  });
  function draw(amount) {
    lines.forEach((line, i) => {
      const t = (i - 18) / 18;
      const height = amount * Math.exp(-6 * t * t);
      const p = (u, v) => [282 + 135*t + u, 260 + 68*t - u/2 - height*v].join(" ");
      line.setAttribute("d", `M${p(-135,0)} C${p(-80,0)} ${p(-44,6)} ${p(-21,52)}
        C${p(-7,80)} ${p(-6,132)} ${p(0,132)} C${p(6,132)} ${p(7,80)} ${p(21,52)}
        C${p(44,6)} ${p(80,0)} ${p(135,0)}`);
    });
    byId("pin").setAttribute("transform", "translate(0 " + 132 * (1 - amount) + ")");
  }
  let value = 1, applied = true, frame;
  draw(value);
  byId("toggle").onclick = () => {
    cancelAnimationFrame(frame);
    applied = !applied;
    byId("toggle").textContent = applied ? "Undo mod" : "Apply mod";
    byId("surface").textContent = applied ? "Preview · mod applied" : "Preview · restored";
    const from = value, target = Number(applied), start = performance.now();
    const reduce = matchMedia("(prefers-reduced-motion: reduce)").matches;
    function animate(time) {
      const t = reduce ? 1 : Math.max(0, Math.min(1, (time - start) / 550));
      value = from + (target - from) * t*t*(3 - 2*t);
      draw(value);
      if (t < 1) frame = requestAnimationFrame(animate);
    }
    frame = requestAnimationFrame(animate);
  };
}

function chart() {
  const body = document.querySelector("tbody");
  const rows = Array.from(body.rows, row => {
    const rect = svg("rect"), bar = svg("svg");
    rect.setAttribute("height", "100%");
    bar.setAttribute("aria-hidden", "true");
    bar.append(rect);
    row.cells[0].append(bar);
    return {row, rect, ns: Number(row.cells[2].textContent)};
  });
  const max = Math.max(...rows.map(item => item.ns));
  const scale = byId("scale"), order = byId("order");
  function update() {
    const f = scale.value === "log" ? Math.log10 : value => value;
    const sorted = rows.slice();
    if (order.value !== "source") sorted.sort((a, b) => order.value === "fast" ? a.ns - b.ns : b.ns - a.ns);
    for (const {row, rect, ns} of sorted) {
      rect.setAttribute("width", 100 * f(ns) / f(max) + "%");
      body.append(row);
    }
  }
  order.onchange = scale.onchange = update;
  update();
}

function copies() {
  for (const button of document.querySelectorAll("[data-copy]")) {
    const label = button.textContent;
    let timer;
    button.setAttribute("aria-live", "polite");
    button.onclick = async () => {
      const source = byId(button.dataset.copy);
      clearTimeout(timer);
      try {
        await navigator.clipboard.writeText(source.textContent);
        button.textContent = "Copied";
      } catch {
        const selection = window.getSelection(), range = document.createRange();
        range.selectNodeContents(source);
        selection.removeAllRanges();
        selection.addRange(range);
        button.textContent = "Copy selection";
      }
      timer = setTimeout(() => { button.textContent = label; }, 2200);
    };
  }
}

if (typeof module !== "undefined") {
  module.exports = {setup, flows, replay};
} else {
  installer();
  recipes();
  walkthrough();
  surface();
  chart();
  copies();
}
