"use strict";

const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync, readdirSync} = require("node:fs");
const {join} = require("node:path");
const root = join(__dirname, "..");
const read = name => readFileSync(join(root, name), "utf8").replaceAll("\r", "");
const media = name => readFileSync(join(root, "docs/media", name));
const landing = read("docs/index.html");
const readme = read("README.md");
const credits = read("docs/media/README.md");
// GitHub's file pages do not play MP4s. Only explicit clicks in the two
// READMEs use a mirror. The browser playground always uses local media.
const revision = readme.match(/https:\/\/cdn\.jsdelivr\.net\/gh\/datphalm\/Voodoo@([a-f0-9]{40})\/docs\/media\//)?.[1];
const stream = "https://cdn.jsdelivr.net/gh/datphalm/Voodoo@" + revision + "/docs/media/";

test("each original has an animated README excerpt, a local video and matching launcher", () => {
  const clips = [
    ["webgl", "shader-xray", "canvas-xray-shader"],
    ["window-portal", "window-portal", "window-portal"],
    ["vscode", "vscode-coop", "vscode-live-coop"],
    ["notepad-chrome", "dino", "dino-multiverse"]
  ];
  const cells = readme.split("\n### ").filter(section => section.includes(".mp4"));
  assert.equal(cells.length, clips.length);
  assert.equal((landing.match(/<video\b/g) || []).length, clips.length + 1);
  assert.doesNotMatch(landing + readme, /sunskipper|runner\.js|play\.js/i);
  const guide = read("docs/LOCAL_DEMOS.md");
  for (const [index, [name, launcher, mod]] of clips.entries()) {
    const cell = cells.find(section => section.includes("docs/media/" + name + ".webp"));
    const clip = "clips/0" + (index + 1) + "-" + name + ".mp4";
    const article = landing.split('<article id="try-' + launcher + '">')[1].split("</article>")[0];
    assert.ok(article.includes('src="media/' + clip + '"'));
    assert.ok(article.includes('poster="media/' + name + '.jpg"'));
    assert.ok(article.includes('id="demo-' + launcher + '"'));
    assert.ok(article.includes("/mods/" + mod + '"'));
    assert.ok(cell.includes('src="docs/media/' + name + '.webp"'));
    assert.ok(cell.includes('href="' + stream + clip + '"'));
    assert.ok(cell.includes('href="mods/' + mod + '/'));
    const anchor = cell.match(/LOCAL_DEMOS\.md#([^"]+)"/)[1];
    assert.ok(guide.split("\n").some(line =>
      line.startsWith("### ") && line.slice(4).toLowerCase().replaceAll(".", "").replaceAll(" ", "-") === anchor), anchor);
    assert.ok(credits.includes("](" + clip + ")"));
    assert.equal(media(clip).toString("ascii", 4, 8), "ftyp");
    assert.equal(media(name + ".jpg").readUInt16BE(), 0xffd8);
    const preview = media(name + ".webp");
    assert.equal(preview.toString("ascii", 8, 12), "WEBP");
    assert.ok(preview.includes("ANIM") && preview.includes("ANMF"));
  }
});

test("both language versions of Video Shelf have audio, matching text and ordered captions", () => {
  assert.ok(landing.includes("media-src 'self'"));
  for (const [, tag] of landing.matchAll(/(<video\b[^>]*>)/g)) {
    assert.match(tag, / controls=/);
    assert.match(tag, / playsinline=/);
    assert.match(tag, / preload="none"/);
    assert.doesNotMatch(tag, / autoplay/);
  }
  const timestamp = value => {
    const [hours, minutes, seconds] = value.split(":").map(Number);
    return hours * 3600 + minutes * 60 + seconds;
  };
  for (const [film, duration, language] of [
    ["shelf", 21, "en"], ["shelf", 21, "vi"]
  ]) {
    const name = film + (language === "vi" ? "-vi" : "") + ".mp4";
    const data = media(name);
    assert.equal(data.toString("ascii", 4, 8), "ftyp");
    assert.ok(data.includes("vide") && data.includes("soun") && data.includes("mp4a"));
    assert.ok(data.indexOf("moov") < data.indexOf("mdat"));
    assert.ok(landing.includes('href="media/' + name + '" lang="' + language + '"'));
    assert.ok(credits.includes("](" + name + ")"));
    const file = film + "." + language + ".vtt";
    assert.ok(credits.includes("](" + file + ")"));
    const [header, ...cues] = media(file).toString("utf8").trim().replaceAll("\r", "").split("\n\n");
    assert.equal(header, "WEBVTT");
    assert.ok(cues.length >= 10);
    let last = 0;
    for (const cue of cues) {
      const [range, line] = cue.split("\n");
      const [start, end] = range.split(" --> ").map(timestamp);
      assert.ok(last <= start && start < end && end <= duration, range);
      assert.ok(credits.replaceAll("’", "'").includes(line.replaceAll("’", "'")), line);
      last = end;
    }
    assert.ok(last > duration - 3);
  }
  assert.ok(credits.includes("Glen Fox") && credits.includes("creativecommons.org/licenses/by/4.0/"));
});

test("the README rule comes from the actual Window Portal manifest", () => {
  const rule = readme.match(/\x60{3}toml\n([^\x60]+)\x60{3}/)[1];
  assert.ok(rule.includes('[rules.preview]') && rule.includes('action = "graft.attach"'));
  assert.ok(read("mods/window-portal/mod.toml").includes(rule));
  const script = "examples/quickstart/portable.py";
  assert.ok(readme.includes(script) && landing.includes(script) && read("README.vi.md").includes(script));
  assert.ok(read(script).includes("v.power(False, 2)"));
});

test("Video Shelf serves only the four clips and the published commands agree", () => {
  const clips = readdirSync(join(root, "docs/media/clips")).sort();
  assert.equal(clips.length, 4);
  assert.ok(clips.every(name => name.endsWith(".mp4") && landing.includes("media/clips/" + name)));
  const guide = read("docs/LOCAL_DEMOS.md");
  const commands = [...landing.matchAll(/<code id="shelf-[a-z]+">([^<]+)<\/code>/g)];
  assert.equal(commands.length, 4);
  for (const [, command] of commands) {
    assert.ok(guide.includes(command), command);
  }
  assert.ok(commands[0][1].endsWith("--bind 127.0.0.1 --directory docs/media/clips"));
  assert.ok(commands[2][1].endsWith("--tab http://127.0.0.1:8000/ --lock"));
  assert.ok(commands[3][1].endsWith("undo --mod video-shelf --app chrome --isolated"));
});

test("both READMEs show four separate working clips without a promotional player", () => {
  const vi = read("README.vi.md");
  const clips = readdirSync(join(root, "docs/media/clips")).map(name => "clips/" + name).sort();
  const count = readdirSync(join(root, "mods"), {withFileTypes:true}).filter(entry => entry.isDirectory()).length;
  assert.match(readme, /Closed-source software is no longer read-only\./);
  assert.ok(readme.includes('href="README.vi.md"') && vi.includes('href="README.md"'));
  assert.ok(revision && clips.length === 4);
  const src = "docs/media/scene-director.webp";
  assert.ok(media("scene-director.webp").includes("ANMF"));
  for (const page of [readme, vi]) {
    assert.ok(page.startsWith('<div align="center">'));
    assert.match(page, /<picture>[\s\S]*voodoo-logo-dark\.svg[\s\S]*voodoo-logo-light\.svg/);
    assert.ok(page.includes("Mod anything.") && page.includes("[" + count + " mod"));
    assert.ok(page.includes("docs/media/README.md#what-you-see"));
    assert.ok(page.includes('src="' + src + '"') && page.indexOf(src) < page.indexOf("docs/media/window-portal.webp"));
    const links = [...page.matchAll(/href="([^"]+\.mp4)"/g)].map(m => m[1]);
    assert.deepEqual([...new Set(links)].sort(), clips.map(name => stream + name));
    const blocks = page.split("\n### ").filter(section => section.includes(".mp4"));
    assert.equal(blocks.length, 4);
    assert.ok(blocks[3].includes("notepad-chrome.webp"));
    assert.doesNotMatch(page, /<table>|<td\b|<video\b/);
    for (const name of clips) {
      const preview = name.slice(9, -4) + ".webp";
      const block = blocks.find(b => b.includes('src="docs/media/' + preview + '"'));
      assert.ok(block?.includes('href="' + stream + name + '"'), name);
    }
  }
  for (const text of [landing, readme, vi, credits, read("docs/LOCAL_DEMOS.md"), read("packaging/release.py")]) {
    assert.doesNotMatch(text, /voodoo(?:-vi)?\.(?:mp4|jpg)|voodoo\.(?:en|vi)\.vtt|52-second|52 giây/i);
  }
});

test("Scene Director previews are local and export the exact document format", () => {
  const {drawingCommand} = require("../docs/app.js");
  const guide = read("docs/LOCAL_DEMOS.md");
  for (const mode of ["home", "wire", "dust", "heart"]) {
    const file = "scene-" + mode + ".jpg";
    assert.ok(landing.includes('src="media/' + file + '"'));
    assert.equal(media(file).readUInt16BE(), 0xffd8);
  }
  const launch = landing.match(/id="launch-scene">([^<]+)/)[1];
  for (const source of [readme,read("README.vi.md"),guide]) assert.ok(source.includes(launch));
  assert.equal(launch, "python -B scripts/demos/scene_director.py --notepad");
  const example = guide.match(/draw\n(?:[.#]{7}\n){6}[.#]{7}/)[0];
  const pixels = example.slice(5).replaceAll("\n", "");
  assert.equal(drawingCommand(pixels), example);
  for (let i = 0; i < 49; i++) {
    const frame = ".".repeat(i) + "#" + ".".repeat(48-i);
    assert.equal(drawingCommand(frame).replaceAll("\n", ""), "draw" + frame);
  }
  for (const bad of [".".repeat(49), "#".repeat(48), "#".repeat(50), pixels + "\n", pixels.slice(1) + "x"]) {
    assert.equal(drawingCommand(bad), "");
  }
  assert.ok(read("docs/gallery.html").includes("index.html#try-scene-director"));
  assert.ok(read("docs/gallery.html").includes("Code for scene-director"));
});
