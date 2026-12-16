"use strict";
const {test} = require("node:test");
const assert = require("node:assert/strict");
const {readFileSync, readdirSync, statSync, existsSync} = require("node:fs");
const {join} = require("node:path");
const {refresh, html, home, report, gallery, catalog, catalogItem} = require("./refresh");
const {setup, flows, replay} = require("../docs/reference");
const read = path => readFileSync(path, "utf8").replaceAll("\r", "");
const page = read(html), landing = read(home), listing = read(gallery);
const markdown = read(report);

test("published numbers match the first report table", () => {
  assert.ok(refresh(page, markdown) === page, "Run node site/refresh.js to update docs/reference.html");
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
  const root = join(__dirname,"..");
  const docs = join(root,"docs");
  for (const source of [page, landing, listing]) {
    const ids = [...source.matchAll(/\sid="([^"]+)"/g)].map(m => m[1]);
    assert.equal(new Set(ids).size, ids.length);
    assert.ok(source.includes("default-src 'none'"));
    assert.ok(source.includes('property="og:image"'));
    for (const [, attr, value] of source.matchAll(/\s(src|href|poster|data-copy|for|aria-controls|aria-labelledby|aria-describedby)="([^"]+)"/g)) {
      if (!["src","href","poster"].includes(attr) || value.startsWith("#")) {
        assert.ok(ids.includes(value.replace(/^#/, "")), value);
      } else if (value.startsWith("https:")) {
        assert.equal(attr, "href");
        const url = new URL(value);
        assert.equal(url.host, "github.com");
        const local = url.pathname.replace(/^\/datphalm\/Voodoo(\/(blob|tree)\/main\/)?/, "");
        assert.ok(statSync(join(root, local)), value);
      } else {
        const [file, anchor] = value.split("#");
        assert.ok(!file.includes("..") && statSync(join(docs, file)).isFile(), file);
        if (anchor) assert.ok(read(join(docs,file)).includes('id="' + anchor + '"'), value);
      }
    }
    for (const [, script] of source.matchAll(/<script src="([^"]+)"/g)) {
      for (const [, id] of read(join(docs, script)).matchAll(/\b(?:byId|byID|el)\("([^"]+)"\)/g)) {
        assert.ok(ids.includes(id), script + ": " + id);
      }
    }
  }
});

test("README uses the same installer, demo and MCP examples", () => {
  const readme = read(join(__dirname, "../README.md"));
  for (const system of ["linux", "mac", "win"]) {
    assert.ok(readme.includes(setup(system, "release")[0]));
  }
  const config = readme.match(/\x60{3}json\n([^\x60]+)\x60{3}/);
  assert.deepEqual(JSON.parse(config[1]), JSON.parse(setup("linux", "mcp", "voodoo")[0]));
  const demos = [...landing.matchAll(/<code id="demo-[\w-]+">([^<]+)<\/code>/g)];
  assert.equal(demos.length, 4);
  for (const [, command] of demos) assert.ok(readme.includes(command), command);
  const picker = landing.match(/<code id="pick-portal">([^<]+)<\/code>/)[1];
  assert.ok(readme.includes(picker) && picker.includes("-Pick -Seconds"));
});

test("fixture selector covers every saved driver recipe with the correct build and replay commands", () => {
  const recipes = join(__dirname, "../examples/drivers/recipes");
  const entries = readdirSync(recipes, {withFileTypes: true}).filter(e => e.isDirectory()).map(e => e.name);
  const options = page.match(/<select id="fixture">([\s\S]+?)<\/select>/)[1];
  const keys = [...options.matchAll(/<option value="([^"]+)">/g)].map(m => m[1]);
  assert.deepEqual(keys.toSorted(), entries.toSorted());
  assert.ok(page.includes(entries.length + " local recipes"));
  for (const key of keys) {
    const manifest = read(join(recipes, key, "mod.toml"));
    const provider = manifest.match(/^\[drivers\.(\w+)\]$/m)[1];
    const backend = manifest.match(/^args = \["-backend","(\w+)"\]$/m)?.[1];
    const {command, requirement, measurement} = replay(key);
    const build = "drivers/" + provider + "/build.ps1";
    assert.ok(statSync(join(__dirname, "..", build)).isFile());
    assert.deepEqual(command.split("\n"), [
      "& ./" + build + (backend ? " -Backend " + backend : ""),
      "go run -mod=readonly ./examples/drivers/demo -replay " + [provider, backend].filter(Boolean).join(" ")
    ]);
    assert.ok(requirement.length > 20);
    assert.match(measurement, provider === "gfx" ? /red → green → red/ :
      provider === "net" ? /hello → hello from VDP → hello/ : /100 → 325 → 100/);
  }
  const initial = replay(keys[0]);
  assert.ok(page.includes(initial.command.replace("&", "&amp;")));
  assert.ok(page.includes(initial.requirement) && page.includes(initial.measurement));
  assert.ok(read(join(__dirname, "../README.md")).includes(initial.command));
  assert.throws(() => replay("gfx-dx12;bad"), RangeError);
  assert.throws(() => replay("constructor"), RangeError);
});

test("public counts and driver documentation match the checkout", () => {
  const root = join(__dirname, "..");
  const {tools} = JSON.parse(read(join(root, "mcp.json"))).mcpServers.voodoo;
  assert.equal(new Set(tools).size, tools.length);
  for (const file of ["docs/reference.html", "docs/index.html"]) {
    assert.ok(read(join(root, file)).includes(tools.length + " MCP tools"));
  }
  assert.ok(read(join(root, "README.md")).includes("[" + tools.length + " tools](mcp.json)"));
  const recipes = read(join(root, "docs/MCP_RECIPES.md"));
  assert.ok(recipes.includes(tools.length + " tool names"));
  for (const name of ["inspect_vdp", "query_graph", "apply_mod", "rollback_mod", "scan_fields", "verify_score",
    "set_score", "undo_score", "export_score_recipe", "apply_score_recipe"]) {
    assert.ok(tools.includes(name) && recipes.includes("`" + name + "`"), name);
  }
  const commands = readdirSync(join(root, "cmd")).filter(s => s.startsWith("voodoo-driver-"));
  const adapters = readdirSync(join(root, "drivers")).filter(s => existsSync(join(root, "drivers", s, "build.ps1")));
  assert.ok(page.includes((commands.length + adapters.length) + " drivers"));
});

test("the rule builder matches the CLI export", () => {
  const manifest = landing.match(/id="manifest">([\s\S]*?)<\/code>/)[1].replaceAll("&gt;", ">");
  const rule = read(join(__dirname, "../cmd/voodoo/demo.go")).match(/const frameRule = \x60([^\x60]+)\x60/)[1];
  assert.equal(manifest, rule.replace("%d","16"));
  assert.ok(landing.includes("go run ./cmd/voodoo demo --sample 24 --budget 16 --out frame-budget"));
});

test("catalog matches the manifests and safely encodes metadata", () => {
  assert.ok(catalog(listing) === listing, "Regenerate the mod catalog with node site/refresh.js");
  const ids = [...listing.matchAll(/<li id="([^"]+)"/g)].map(m=>m[1]);
  const dirs = readdirSync(join(__dirname, "../mods"), {withFileTypes:true}).filter(d=>d.isDirectory()).map(d=>d.name);
  assert.deepEqual(ids,dirs.sort());
  const encode = s => s.trimEnd().replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
  for (const id of ids) {
    const block = listing.split('<dialog id="code-' + id + '"')[1].split("</dialog>")[0];
    assert.ok(block.includes(encode(read(join(__dirname, "../mods", id, "mod.toml")))), id);
    if (id === "scene-director") {
      assert.ok(block.includes(encode(read(join(__dirname, "../mods", id, "particles.js")))));
    }
    if (id === "gravity") {
      assert.ok(block.includes(encode(read(join(__dirname, "../mods/gravity/spectrum.js")))));
    }
    if (["video-shelf", "scene-director", "gravity"].includes(id)) {
      assert.ok(block.includes(encode(read(join(__dirname, "../mods", id, "mod.js")))));
    }
  }
  const manifest = read(join(__dirname, "../mods/window-portal/mod.toml"));
  const item = catalogItem("window-portal", manifest.replace("Window Portal", "<A & B>"));
  assert.ok(item.includes("&lt;A &amp; B&gt;"));
  assert.throws(()=>catalogItem("constructor",manifest));
  assert.throws(()=>catalogItem("window-portal", manifest.replace('"bus"','"<img>"')));
  assert.throws(()=>catalogItem("window-portal", manifest.replace("description =", "missing =")));
});

test("filter uses all terms and intersects exact target and capability", () => {
  const {matchesMod} = require("../docs/gallery");
  const card = {text:"chrome canvas x-ray", targets:["chrome", "edge"],caps:["dom","shader"]};
  assert.ok(matchesMod(card,"  X-RAY canvas ", "chrome", "shader"));
  assert.ok(matchesMod(card,"", "", ""));
  assert.ok(!matchesMod(card,"canvas webgl", "", ""));
  assert.ok(!matchesMod(card,"", "code", ""));
  assert.ok(!matchesMod(card,"", "", "dom2"));
});

test("the rule builder accepts exactly one integer per setting in the CLI range", () => {
  const {ruleSettings} = require("../docs/app");
  assert.deepEqual(ruleSettings("?sample=64&budget=1&extra=omit"), {sample:64, budget:1});
  assert.deepEqual(ruleSettings("?sample=1&sample=1&budget=8"), {budget:8});
  for (const input of ["", "0", "65", "-1", "01", "1e1", "0x10", "2.5", " 16", "1\n", "1 --out dir"]) {
    assert.deepEqual(ruleSettings("?budget=" + encodeURIComponent(input)), {});
  }
});

test("links round-trip only the settings and offline examples never copy a path", () => {
  const {ruleSettings, shareBase, ruleExample} = require("../docs/app");
  const page = new URL("https://tester@example.org/Voodoo/?extra=omit#showcase");
  const {link, command} = ruleExample(shareBase(page), 12, 16);
  assert.equal(link, "https://example.org/Voodoo/?sample=12&budget=16#studio");
  assert.deepEqual(ruleSettings(new URL(link).search), {sample:12, budget:16});
  assert.equal(command, "go run ./cmd/voodoo demo --sample 12 --budget 16");
  assert.equal(shareBase(new URL("http://localhost:8080/demo/")), "http://localhost:8080/demo/");
  const disk = new URL("file:///private/local/playground/index.html");
  assert.deepEqual(ruleExample(shareBase(disk), 12, 16), {link:null, command});
});
