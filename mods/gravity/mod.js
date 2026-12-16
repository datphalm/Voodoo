// Chrome samples brightness. VS Code picks characters and reports the destination.
const cols = 84, rows = 36, palette = " .:-=+*#%@";
const status = voodoo.mount(document.createElement("output"));
status.hidden = true;
status.dataset.voodooMod = "gravity";
const phase = value => status.dataset.phase = value;
function viewport(rect) {
  // screenX and outerWidth are in desktop logical pixels. Account for
  // VS Code zoom separately from the Windows scale.
  const zoom = location.protocol === "vscode-file:" ? (outerWidth-16) / innerWidth : 1;
  const edge = (outerWidth - innerWidth * zoom) / 2;
  return [((screenX + edge) / zoom + rect.left) * devicePixelRatio,
    ((screenY + outerHeight - edge) / zoom - innerHeight + rect.top) * devicePixelRatio,
    rect.width * devicePixelRatio, rect.height * devicePixelRatio];
}

if (location.protocol === "vscode-file:" && location.host === "vscode-app" &&
    location.pathname.endsWith("/workbench.html")) {
  // Four cells under the graph's 1,024 character limit. No editor data leaves the workbench.
  document.body.prepend(status);
  status.id = "gravity-workbench";
  status.setAttribute("aria-label", "waiting");
  const group = (prefix, size) => Array.from({length:size}, (_, i) => {
    const span = document.createElement("span");
    span.className = "gravity-" + prefix;
    span.id = span.className + "-" + i;
    span.textContent = "waiting";
    status.append(span);
    return span;
  });
  const input = group("in", 4), output = group("out", 5);
  function destination() {
    const tab = document.querySelector(".tab.active");
    const editor = document.querySelector(".editor-instance .monaco-editor[data-uri]");
    const line = editor?.querySelector(".view-lines .view-line");
    if (tab?.querySelector(".label-name")?.textContent !== "Gravity.txt" || tab.classList.contains("dirty") ||
        !editor?.dataset.uri.endsWith("/Gravity.txt") || !line || !innerWidth || !line.getBoundingClientRect().height ||
        line.textContent.trim()) return;
    const font = getComputedStyle(line);
    const pen = document.createElement("canvas").getContext("2d");
    pen.font = font.fontSize + " " + font.fontFamily;
    const [x, y, , h] = viewport(line.getBoundingClientRect());
    const w = pen.measureText("M").width * devicePixelRatio;
    if ([x, y, w, h].every(Number.isFinite) && w > 1 && h > 1) return [x, y+h, w*cols, h*rows];
  }
  const observer = new MutationObserver(() => {
    const cells = input.map(s => s.textContent);
    if (!cells.every(s => /^[a-f0-9]{756}$/.test(s))) return;
    const target = destination();
    if (!target) return;
    const values = cells.join("");
    const glyphs = Array.from(values, c => palette[Math.round(parseInt(c, 16) * .6)]);
    const lines = Array.from({length: rows}, (_, i) => glyphs.slice(i * cols, (i+1) * cols).join("").trimEnd());
    for (let j=0; j<4; j++) output[j].textContent = JSON.stringify(lines.slice(9*j,9*j+9));
    output[4].textContent = JSON.stringify(target);
    phase("sent");
  });
  for (const cell of input) observer.observe(cell, {characterData:true, subtree:true});
  voodoo.onCleanup(() => observer.disconnect());
  let previous, stable = 0;
  function ready() {
    if (voodoo.signal.aborted) return;
    const layout = JSON.stringify(destination());
    stable = layout && layout === previous ? stable + 1 : 0;
    previous = layout;
    if (stable < 4) return voodoo.timeout(ready, 100);
    phase("ready");
    status.setAttribute("aria-label","ready");
  }
  document.fonts.ready.then(ready);
} else if (location.protocol === "http:" && location.hostname === "127.0.0.1" &&
           /^\/gravity\/source\.(png|jpg)$/.test(location.pathname) && document.contentType.startsWith("image/")) {
  const photo = document.querySelector("img");
  if (!photo) throw Error("Select the isolated image tab");
  await photo.decode();
  const {spectrum} = await import(new URL("/gravity/spectrum.js", location.origin).href);
  const original = photo.getAttribute("style"), before = document.title;
  const audio = new AudioContext();
  const quiet = audio.createGain();
  quiet.gain.value = .16;
  quiet.connect(audio.destination);
  const view = voodoo.mount(document.createElement("canvas"));
  Object.assign(view, {width:864, height:1152});
  Object.assign(view.style, {position:"fixed", inset:"0", margin:"auto", maxWidth:"100vw",
    maxHeight:"100vh", width:"auto", height:"auto", pointerEvents:"none", display:"none"});
  const ctx = view.getContext("2d");
  let player, raf, revision = 0, buffer, plot;
  const reduced = !location.search.includes("motion=on") && matchMedia("(prefers-reduced-motion: reduce)").matches;
  voodoo.style("html:has([data-voodoo-mod=gravity]) { overflow:hidden }");
  const hit = voodoo.mount(document.createElement("div"));
  Object.assign(hit.style, {position:"fixed", inset:"0", cursor:"pointer"});
  function stop() { player?.stop(); cancelAnimationFrame(raf); }
  function restore() {
    stop();
    if (original === null) photo.removeAttribute("style");
    else photo.setAttribute("style", original);
    view.style.display = "none";
    document.title = before;
    if (buffer) phase("restored");
  }
  voodoo.onCleanup(() => { restore(); audio.close(); });

  function play() {
    stop();
    photo.style.opacity = "0";
    view.style.display = "block";
    player = audio.createBufferSource();
    player.buffer = buffer;
    player.connect(quiet);
    const start = audio.currentTime;
    player.start();
    document.title = "Gravity-" + String(revision).padStart(2,"0") + ".wav · Spectrogram";
    function paint() {
      const t = (audio.currentTime - start) / buffer.duration;
      const x = reduced || audio.state !== "running" ? view.width : Math.round(t * view.width);
      ctx.clearRect(0,0,view.width,view.height);
      ctx.save();
      ctx.beginPath();
      ctx.rect(0,0,x,view.height);
      ctx.clip();
      ctx.drawImage(plot,0,0,view.width,view.height);
      ctx.restore();
      if (x < view.width) {
        ctx.fillStyle = "#90ffef";
        ctx.fillRect(x,0,3,view.height);
        raf = requestAnimationFrame(paint);
      } else phase("revealed");
    }
    phase("playing");
    paint();
  }

  const local = (path, options) => fetch("/gravity/" + path, {credentials:"omit", redirect:"error",
    signal:voodoo.signal, cache:"no-store", ...options});
  async function listen() {
    const response = await local("signal.wav?after=" + revision);
    if (response.status === 200) {
      const next = Number(response.headers.get("X-Revision"));
      const bytes = await response.arrayBuffer();
      // Decode at the file's native rate. Only PCM enters the spectrum.
      const decoded = await new OfflineAudioContext(1,1,8000).decodeAudioData(bytes);
      if (voodoo.signal.aborted) return;
      plot = spectrum(decoded.getChannelData(0));
      buffer = decoded;
      revision = next;
      play();
    }
    if (!voodoo.signal.aborted) voodoo.timeout(poll, 220);
  }
  function poll() {
    listen().catch(() => { if (!voodoo.signal.aborted) phase("disconnected"); });
  }

  async function send(values) {
    try {
      const source = viewport(photo.getBoundingClientRect());
      const res = await local("transfer", {method:"POST", headers:{"Content-Type":"application/json"},
        body:JSON.stringify({source, values, reduced})});
      if (!res.ok || voodoo.signal.aborted) throw Error("Transfer cancelled");
      phase("editing");
      if (!reduced) photo.style.transition = "opacity 260ms ease-out";
      photo.style.opacity = "0";
      document.title = "Gravity.txt · Edit line 1 in VS Code and save";
      poll();
    } catch { phase("failed"); }
  }

  function launch() {
    audio.resume().catch(() => {});
    if (buffer) return play();
    if (status.dataset.phase !== "ready") return;
    const input = document.createElement("canvas");
    input.width = cols;
    input.height = rows;
    const pen = input.getContext("2d");
    pen.imageSmoothingQuality = "high";
    const size = Math.max(photo.naturalWidth, photo.naturalHeight);
    const w = cols * photo.naturalWidth / size, h = rows * photo.naturalHeight / size;
    pen.drawImage(photo, (cols-w)/2, (rows-h)/2, w, h);
    const p = pen.getImageData(0,0,cols,rows).data;
    const values = Array.from({length:cols*rows}, (_,i) => Math.round(
      (.213 * p[4*i] + .715 * p[4*i+1] + .072 * p[4*i+2]) * p[4*i+3]/255));
    const ceiling = [...values].sort((a,b) => b-a)[15] || 255;
    phase("sending");
    send(values.map(v => Math.round(15 * Math.min(1, v / ceiling)).toString(16)).join(""));
  }
  voodoo.listen(window,"keydown", e => {
    if (e.repeat || e.ctrlKey || e.altKey || e.metaKey) return;
    if (e.key === "Escape") restore();
    if (e.key === "Enter" || e.key === " ") { e.preventDefault(); launch(); }
  });
  voodoo.listen(hit,"click", e => { e.preventDefault(); launch(); }, true);
  phase("ready");
} else {
  throw Error("Use the Gravity launcher with a fresh image tab and a disposable workbench");
}
