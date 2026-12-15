import {test} from "node:test";
import assert from "node:assert/strict";
import {tab} from "../browser-fixture.mjs";

function listing(...names) {
  const page = tab("video-shelf");
  const {document} = page;
  document.querySelector = selector => selector === "body > h1" ? {textContent:"Directory listing for /"} : null;
  document.querySelectorAll = selector => {
    assert.equal(selector, "body > ul > li > a[href]");
    return names.map(name => ({getAttribute: key => key === "href" ? name : null}));
  };
  const create = document.createElement;
  document.createElement = tag => {
    const el = create(tag);
    if (tag === "video") Object.assign(el, {
      paused:true,
      pause() { this.paused = true; this.dispatchEvent(new Event("pause")); },
      play() { this.paused = false; this.dispatchEvent(new Event("play")); },
      removeAttribute(key) { delete this[key]; },
      load() { this.loaded = true; }
    });
    return el;
  };
  return page;
}

test("only direct local clips play, one at a time, and undo releases them", async () => {
  const page = listing("demo-1.mp4", "a_b.MP4", "file.txt", "../other.mp4", "https://example.org/a.mp4",
    "//example.org/a.mp4", "?x=vid.mp4", "%2e%2e%2fsecret.mp4", "sub/b.mp4");
  const shelf = await page.apply();
  assert.equal(shelf.id, "video-shelf");
  const cards = shelf.children[1].children;
  assert.equal(cards.length, 2);
  const [a,b] = cards.map(card => card.children[0]);
  assert.equal(a.src, "http://127.0.0.1:8000/demo-1.mp4");
  assert.equal(b.src, "http://127.0.0.1:8000/a_b.MP4");
  assert.ok(a.controls && b.controls && a.paused && b.paused);
  a.play();
  b.play();
  assert.ok(a.paused && !b.paused);
  assert.equal(cards[0].dataset.playing, undefined);
  assert.equal(cards[1].dataset.playing, "true");
  page.undo();
  assert.ok([a,b].every(v => v.paused && !v.src && v.loaded));
});

test("leave unrelated pages, empty lists and oversized listings alone", async () => {
  const foreign = listing("demo.mp4");
  foreign.w.location = new URL("https://example.org/");
  const other = listing("demo.mp4");
  other.document.querySelector = () => null;
  for (const page of [foreign, other, listing("nothing.txt"), listing(...Array(13).fill("demo.mp4"))]) {
    await assert.rejects(page.apply(), /local Python|simple MP4/);
    page.undo();
  }
});
