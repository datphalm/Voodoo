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
  const cells = [...readme.matchAll(/<td\b[^>]*>([\s\S]*?)<\/td>/g)].map(m => m[1]);
  assert.equal(cells.length, clips.length);
  assert.equal((landing.match(/<video\b/g) || []).length, clips.length + 2);
  assert.doesNotMatch(landing + readme, /sunskipper|runner\.js|play\.js/i);
  const guide = read("docs/LOCAL_DEMOS.md");
  for (const [index, [name, launcher, mod]] of clips.entries()) {
    const cell = cells[index];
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

test("both language versions of each film have audio, matching text and ordered captions", () => {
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
    ["voodoo", 52, "en"], ["voodoo", 52, "vi"], ["shelf", 21, "en"], ["shelf", 21, "vi"]
  ]) {
    const name = film + (language === "vi" ? "-vi" : "") + ".mp4";
    const data = media(name);
    assert.equal(data.toString("ascii", 4, 8), "ftyp");
    assert.ok(data.includes("vide") && data.includes("soun") && data.includes("mp4a"));
    assert.ok(data.indexOf("moov") < data.indexOf("mdat"));
    assert.ok(landing.includes('href="media/' + name + '" lang="' + language + '"'));
    assert.ok(readme.includes('href="' + stream + name + '"'));
    const file = film + "." + language + ".vtt";
    assert.ok(credits.includes("](" + file + ")"));
    const [header, ...cues] = media(file).toString("utf8").trim().replaceAll("\r", "").split("\n\n");
    assert.equal(header, "WEBVTT");
    assert.ok(cues.length >= (film === "shelf" ? 10 : 18));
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
  assert.ok(readme.includes(script) && landing.includes(script) && credits.includes(script));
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
    assert.ok(readme.includes(command) && guide.includes(command), command);
  }
  assert.ok(commands[0][1].endsWith("--bind 127.0.0.1 --directory docs/media/clips"));
  assert.ok(commands[2][1].endsWith("--tab http://127.0.0.1:8000/ --lock"));
  assert.ok(commands[3][1].endsWith("undo --mod video-shelf --app chrome --isolated"));
});

test("both READMEs keep the same five previews, eight recordings and runnable Shelf commands", () => {
  const vi = read("README.vi.md");
  const videos = readdirSync(join(root, "docs/media/clips")).map(name => "clips/" + name)
    .concat(["shelf.mp4", "shelf-vi.mp4", "voodoo.mp4", "voodoo-vi.mp4"]);
  assert.ok(readme.includes('href="README.vi.md"') && vi.includes('href="README.md"'));
  const previews = ["notepad-chrome", "vscode", "webgl", "window-portal", "shelf"];
  for (const name of previews) assert.ok(media(name + ".webp").includes("ANMF"));
  for (const page of [readme, vi]) {
    assert.ok(revision);
    const links = [...page.matchAll(/href="([^"]+\.mp4)"/g)].map(m => m[1]);
    assert.deepEqual([...new Set(links)].sort(), videos.map(path => stream + path).sort());
    assert.ok(page.includes("docs/media/README.md#what-you-see"));
    assert.ok(page.includes("docs/media/README.md#video-shelf"));
    for (const name of previews) assert.ok(page.includes('src="docs/media/' + name + '.webp"'), name);
    for (const [, command] of landing.matchAll(/<code id="shelf-[a-z]+">([^<]+)<\/code>/g)) {
      assert.ok(page.includes(command), command);
    }
    const count = readdirSync(join(root, "mods"), {withFileTypes:true}).filter(entry => entry.isDirectory()).length;
    assert.ok(page.includes(">" + count + " mod"));
  }
});
