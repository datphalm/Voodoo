// A Python HTTP directory listing is the input. Never crawl the filesystem.
if (location.protocol !== "http:" || location.hostname !== "127.0.0.1" ||
    location.pathname !== "/" || location.search ||
    document.querySelector("body > h1")?.textContent !== "Directory listing for /" ||
    document.querySelector("#video-shelf")) {
  throw Error("Select the root of a local Python directory listing on 127.0.0.1");
}
const files = [];
for (const link of document.querySelectorAll("body > ul > li > a[href]")) {
  const name = link.getAttribute("href");
  if (!/^[a-z0-9][a-z0-9._-]*\.mp4$/i.test(name)) continue;
  // Build a direct URL from the listing origin, independent of any base tag.
  files.push({name, url: new URL(name, location.origin).href});
}
if (!files.length || files.length > 12) throw Error("Use a folder with 1–12 simple MP4 filenames");

function add(parent, tag, text = "") {
  const el = document.createElement(tag);
  el.textContent = text;
  parent.append(el);
  return el;
}
const shelf = voodoo.mount(document.createElement("section"));
shelf.id = "video-shelf";
shelf.dataset.voodooMod = "video-shelf";
shelf.setAttribute("aria-label", "Video Shelf");
const header = add(shelf, "header");
add(header, "strong", "Video Shelf");
add(header, "span", files.length === 1 ? "1 video" : files.length + " videos");
const grid = add(shelf, "div");
const players = [];
voodoo.onCleanup(() => {
  for (const video of players) {
    video.pause();
    video.removeAttribute("src");
    video.load();
  }
});

for (const {name, url} of files) {
  const item = add(grid, "figure");
  const video = add(item, "video");
  players.push(video);
  video.controls = video.playsInline = true;
  video.preload = "metadata";
  video.setAttribute("aria-label", name);
  video.src = url;
  const label = add(item, "figcaption");
  add(label, "span", String(players.length).padStart(2, "0"));
  add(label, "a", name).href = url;
  voodoo.listen(video, "play", () => {
    for (const other of players) if (video !== other && !other.paused) other.pause();
    item.dataset.playing = "true";
  });
  voodoo.listen(video, "pause", () => { delete item.dataset.playing; });
}

// Keep the existing heading, links and nodes. All styling belongs to this mod.
voodoo.style(`
  body:has(> #video-shelf) {
    margin:0; background:#101216; color:#f4f3ed; color-scheme:dark;
    font:16px/1.45 system-ui,sans-serif; padding:clamp(14px,3vh,32px) 5vw;
  }
  body:has(> #video-shelf) > :is(hr,ul) { display:none }
  body:has(> #video-shelf) > h1, #video-shelf {
    max-width:min(1100px,125vh); margin:0 auto;
  }
  body:has(> #video-shelf) > h1 {
    font:14px/1.5 ui-monospace,Consolas,monospace; color:#93dfd4;
  }
  #video-shelf header, #video-shelf figcaption { display:flex; align-items:center; gap:14px }
  #video-shelf header { justify-content:space-between; margin:4px 0 2vh }
  #video-shelf strong { font-size:clamp(26px,4.4vh,46px); letter-spacing:-.05em }
  #video-shelf span { color:#ff946d; font:14px ui-monospace,Consolas,monospace }
  #video-shelf > div { display:grid; grid-template-columns:repeat(2,minmax(0,1fr)); gap:2vh }
  #video-shelf figure { background:#1b1e24; border:1px solid #3b414b; border-radius:12px;
    margin:0; overflow:hidden; min-width:0 }
  #video-shelf figure[data-playing] { border-color:#90e4d7 }
  #video-shelf video { display:block; width:100%; aspect-ratio:16/9; background:#07090c }
  #video-shelf figcaption { padding:9px 16px; font-weight:500; font-size:15px }
  #video-shelf a { color:inherit; text-underline-offset:3px; overflow-wrap:anywhere }
  #video-shelf a:hover { color:#93dfd4 }
  #video-shelf video:focus-visible { outline-offset:-3px; outline:3px solid #93dfd4 }
  @media(max-width:640px){ #video-shelf > div { grid-template-columns:1fr } }
`);
