"use strict";

const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync} = require("node:fs");
const {join} = require("node:path");
const vm = require("node:vm");

const read = path => readFileSync(join(__dirname, "..", path), "utf8").replaceAll("\r", "");
const {Gravity, GravitySignal} = vm.runInNewContext(read("docs/gravity-signal.js") + "\n" +
  read("docs/gravity.js") + "\n({Gravity, GravitySignal})");
const {samples} = GravitySignal.data;

test("Gravity exports standard PCM, with different signals for a different picture or caption", () => {
  const [name, ...rows] = samples.moon;
  const bytes = Gravity.encode(rows, name);
  const sound = Gravity.decode(bytes);
  assert.equal(Buffer.from(bytes).subarray(0,4).toString(), "RIFF");
  assert.equal(sound.length, 35600);
  assert.ok(sound.every(v => Math.abs(v) < .42));
  assert.ok(sound.some(v => Math.abs(v) > .3));
  assert.deepEqual(Gravity.encode(rows, name.toLowerCase()), bytes);
  assert.notDeepEqual(Gravity.encode(rows, "A"), bytes);
  assert.notDeepEqual(Gravity.encode(samples.earth.slice(1), name), bytes);
  for (const caption of ["<>", "FOO_BAR", "X".repeat(13), "😊"]) {
    assert.throws(() => Gravity.encode(rows, caption));
  }
  assert.throws(() => Gravity.decode(bytes.slice(0, 144)));
  new Uint8Array(bytes)[22] = 2;
  assert.throws(() => Gravity.decode(bytes));
});

test("Gravity's spectrum follows the PCM even when there is no source image", () => {
  const silent = Array(36).fill("");
  const input = Gravity.decode(Gravity.encode(silent, ""));
  assert.ok(GravitySignal.magnitudes(input).energy.every(n => n === 0));
  const tone = Float32Array.from({length:8000}, (_,i) => Math.sin(Math.PI*i/4));
  const {energy, width, height} = GravitySignal.magnitudes(tone);
  const center = Array.from({length:height}, (_,i) => energy[i*width + Math.floor(width/2)]);
  assert.equal(height-1-center.indexOf(Math.max(...center)), 64);
  const rows = [...silent];
  rows[2] = " ".repeat(30)+"@";
  const result = GravitySignal.magnitudes(Gravity.decode(Gravity.encode(rows, "")));
  const peak = result.energy.reduce((i,x,j,a) => x > a[i] ? j : i, 0);
  assert.ok(Math.abs(peak % result.width * 32/400 - 33) < .5);
  assert.ok(Math.abs(result.height - 1 - Math.floor(peak/result.width) - 118) < 2);
});

test("Gravity has a local walkthrough and keeps the promotional films out of the repo", () => {
  for (const file of ["README.md","README.vi.md"]) {
    const md = read(file);
    assert.ok(md.includes("docs/media/gravity.webp") && md.includes("docs/gravity.html"));
    assert.ok(md.indexOf("gravity.webp") < md.indexOf("scene-director.webp"));
    assert.ok(md.includes("python -B scripts/demos/gravity.py"));
    assert.doesNotMatch(md,/Gravity-(Wide|Vertical)|One-take\.mp4/i);
  }
  const preview = readFileSync(join(__dirname, "../docs/media/gravity.webp"));
  assert.ok(preview.includes("ANMF"));
  const page = read("docs/gravity.html");
  assert.match(page, /default-src 'none'/);
  assert.match(page, /gravity-signal\.js/);
  assert.match(page, /id="sound-file"/);
  assert.match(read("docs/gallery.html"), /href="gravity.html"/);
});

test("Rift opens the page and keeps the Gravity and Scene Director walkthroughs", () => {
  const page = read("docs/index.html");
  const hero = page.slice(page.indexOf('class="wrap hero"'),page.indexOf("</section>"));
  assert.match(hero, /href="#try-rift"/);
  assert.match(hero, /id="rift-shot"/);
  assert.match(page, /href="gravity.html"/);
  assert.match(page, /id="gravity-shot"/);
  assert.ok(page.indexOf('id="gravity-shot"') > page.indexOf('id="showcase"'));
  assert.match(page, /python -B scripts\/demos\/rift\.py --check/);
  assert.doesNotMatch(hero,/Notepad/i);
  assert.ok(page.indexOf('id="try-scene-director"') > page.indexOf('id="showcase"'));
  for (const name of ["gravity.webp","gravity-still.jpg","rift.webp","rift-still.jpg"]) {
    assert.ok(read("packaging/release.py").includes("media/" + name));
  }
});
