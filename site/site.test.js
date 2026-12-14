"use strict";
const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync, statSync} = require("node:fs");
const {join} = require("node:path");
const {refresh, html, report} = require("./refresh");
const {setup, flows} = require("./app");
const read = path => readFileSync(path, "utf8").replaceAll("\r", "");
const page = read(html);
const markdown = read(report);

test("published numbers match the first report table", () => {
  assert.ok(refresh(page, markdown) === page, "Run node site/refresh.js to update site/index.html");
  const extra = "\n\n| Comparison | ns/op |\n| --- | --- |\n| next | 0 |";
  assert.equal(refresh(page, markdown + extra), page);
  assert.throws(() => refresh(page, markdown.replace("ns/op", "ms/op")));
  assert.throws(() => refresh(page, markdown.replace(/\| (\d+) \| [\d.]+ \|/, "| $1 | NaN |")));
  const escaped = refresh(page, markdown.replace("Graph selector", "A < B & C"));
  assert.ok(escaped.includes("A &lt; B &amp; C"));
});

test("every platform has independent source, install, CLI and MCP snippets", () => {
  for (const platform of ["linux", "mac", "win"]) {
    const win = platform === "win";
    assert.match(setup(platform, "source")[0], win ? /voodoo\.exe doctor/ : /\.\/voodoo doctor/);
    const [command, note] = setup(platform, "release");
    assert.ok(command.includes("/releases/latest/download/install." + (win ? "ps1" : "sh")));
    assert.ok(note.includes("only after a release"));
    assert.ok(setup(platform, "cli")[0].includes("voodoo doctor --json"));
    for (const path of ["", "   ", "/a b/bin/voodoo", "D:\\Example Tool\\voodoo.exe", '"</code>']) {
      assert.deepEqual(JSON.parse(setup(platform, "mcp", path)[0]), {
        mcpServers: {voodoo: {command: path.trim() || "voodoo", args: ["mcp"]}}
      });
    }
  }
});

test("guide examples and static links resolve without a server", () => {
  assert.equal(flows.wish[1][2], "voodoo wish compile --from-trace trace.json --event 1 --out replay-mod");
  assert.equal(flows.wish[2][2], "voodoo verify replay-mod");
  assert.equal(flows.wal.at(-1)[2], "voodoo undo --recover");
  const ids = [...page.matchAll(/\sid="([^"]+)"/g)].map(m => m[1]);
  assert.equal(new Set(ids).size, ids.length);
  for (const [, attr, value] of page.matchAll(/\s(src|href|data-copy|for)="([^"]+)"/g)) {
    if (attr === "data-copy" || attr === "for" || value.startsWith("#")) {
      assert.ok(ids.includes(value.replace(/^#/, "")), value);
    } else if (value.startsWith("https:")) {
      assert.equal(attr, "href");
      const url = new URL(value);
      assert.equal(url.host, "github.com");
      const local = url.pathname.replace(/^\/datphalm\/Voodoo(\/(blob|tree)\/main\/)?/, "");
      assert.ok(statSync(join(__dirname, "..", local)));
    } else {
      assert.ok(!value.includes("..") && statSync(join(__dirname, value)).isFile());
    }
  }
  for (const [, id] of read(join(__dirname, "app.js")).matchAll(/byId\("([^"]+)"\)/g)) {
    assert.ok(ids.includes(id), id);
  }
});

test("README uses the same installer, demo and MCP examples", () => {
  const readme = read(join(__dirname, "../README.md"));
  for (const system of ["linux", "mac", "win"]) {
    assert.ok(readme.includes(setup(system, "release")[0]));
  }
  const config = readme.match(/\x60{3}json\n([^\x60]+)\x60{3}/);
  assert.deepEqual(JSON.parse(config[1]), JSON.parse(setup("linux", "mcp", "voodoo")[0]));
  const demos = [...page.matchAll(/<code id="demo-\d+">([^<]+)<\/code>/g)];
  assert.equal(demos.length, 4);
  for (const [, command] of demos) assert.ok(readme.includes(command), command);
});
