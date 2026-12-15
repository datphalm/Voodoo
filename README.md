<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/voodoo-logo-dark.svg" />
    <img src="docs/assets/voodoo-logo-light.svg" width="300" alt="Voodoo" />
  </picture>
</p>

<h2 align="center">Mod anything.</h2>
<p align="center">Give running apps features they never shipped, without changing their source.<br/>
Voodoo is a local runtime for connecting apps, changing what they do and replaying those changes as mods.</p>
<p align="center">
  <a href="#showcases">Four demos</a> · <a href="#quickstart">Quickstart</a> · <a href="mods/">15 mods</a> · <a href="docs/WRITING_A_DRIVER.md">Drivers</a> · <a href="#connect-a-coding-agent">MCP</a> · <a href="README.vi.md">Tiếng Việt</a>
</p>

<p align="center">
  <strong>Watch with sound · 52s</strong> · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/voodoo.mp4">English</a> · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/voodoo-vi.mp4">Tiếng Việt</a> · <a href="docs/media/README.md">Files &amp; transcript</a>
</p>

## Showcases

<table>
<tr>
<td width="50%" valign="top">
<strong>See through a Three.js scene</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4"><img width="100%" src="docs/media/webgl.webp" alt="The spinning city changes from solid to X-ray, CRT and wireframe in the same tab." /></a><br/>
Swap render passes without a reload.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4">Watch</a> · <a href="mods/canvas-xray-shader/mod.toml">Rule</a> · <a href="docs/LOCAL_DEMOS.md#3-switch-webgl-passes">Run</a>
</td>
<td width="50%" valign="top">
<strong>Pin a window to Terminal</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4"><img width="100%" src="docs/media/window-portal.webp" alt="A live radar preview follows Terminal as the window moves. Undo removes the preview." /></a><br/>
Move Terminal. The preview follows.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4">Watch</a> · <a href="mods/window-portal/mod.toml">Rule</a> · <a href="docs/LOCAL_DEMOS.md#2-dock-a-live-window">Run</a>
</td>
</tr>
<tr>
<td valign="top">
<strong>Pair two VS Code windows</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4"><img width="100%" src="docs/media/vscode.webp" alt="Two VS Code workbenches mirror edits and peer cursors through a local relay." /></a><br/>
Share cursors and edits without extensions.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4">Watch</a> · <a href="mods/vscode-live-coop/mod.js">Mod</a> · <a href="docs/LOCAL_DEMOS.md#4-pair-in-vs-code-without-extensions">Run</a>
</td>
<td valign="top">
<strong>Control Chrome from Notepad</strong><br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4"><img width="100%" src="docs/media/notepad-chrome.webp" alt="Typing night in the chosen Notepad document toggles the sky in Chrome." /></a><br/>
Type <code>night</code> here. Change the sky there.<br/>
<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4">Watch</a> · <a href="mods/dino-multiverse/mod.toml">Rule</a> · <a href="docs/LOCAL_DEMOS.md#1-control-chrome-from-notepad">Run</a>
</td>
</tr>
</table>

Click any preview to play via jsDelivr. [Original files on GitHub](docs/media/README.md#what-you-see) · Recorded on Windows without sound.

[Littlest Tokyo](docs/media/README.md#credits) by Glen Fox, CC BY 4.0. The current launchers use a local WebGL scene and temporary VS Code scratchpads to keep the demos separate from your work.

## Mod the folder you just watched

Try this on the four clips above. [Their directory](docs/media/clips/) contains four MP4s and no `index.html`. Python serves its ordinary list of links. [Video Shelf](mods/video-shelf/mod.js) turns those links into players in the same tab. Start another clip and the first pauses.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/shelf.mp4"><img width="100%" src="docs/media/shelf.webp" alt="Python directory links turn into four inline players and return after undo. The server receives one request for the page." /></a>

**Watch 21 seconds** · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/shelf.mp4">English</a> · <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/shelf-vi.mp4">Tiếng Việt</a> · [Files & transcript](docs/media/README.md#video-shelf)

<details>
<summary>Run it with Python, Chrome and Go</summary>

Use a checkout with Python 3.10+, Chrome and Go 1.27. Start in the repository root with a free isolated Chrome session. On Windows, use `python` for `python3`.

In the first terminal, serve only the recording folder on loopback.

```sh
python3 -m http.server 8000 --bind 127.0.0.1 --directory docs/media/clips
```

In another terminal at the repository root, run one line at a time. Look at the tab after each command.

```sh
go run ./cmd/voodoo attach chrome --isolated --url http://127.0.0.1:8000/
go run ./cmd/voodoo apply mods/video-shelf chrome --isolated --tab http://127.0.0.1:8000/ --lock
go run ./cmd/voodoo undo --mod video-shelf --app chrome --isolated
```

The original list returns. Check the server log for a single `GET / HTTP/1.1` plus separate requests for the clips. Close the isolated window and stop the server with Ctrl+C. [Supported filenames and cleanup](docs/LOCAL_DEMOS.md#video-shelf)

</details>

## How does a mod work?

Take [Window Portal](mods/window-portal/mod.toml). Pick a source and a host window. This rule attaches a live thumbnail when the mod starts.

```toml
[rules.preview]
trigger = "apply"
action = "graft.attach"
args = '{"destination":{"left":8,"top":40,"right":344,"bottom":229},"fit":"cover","clientOnly":true,"opacity":255}'
```

Windows draws the thumbnail. The mod declares its position and capabilities. The [launcher](scripts/demos/demo-window-portal.ps1) checks that the preview follows the host and releases the thumbnail on undo. Neither app needs a plugin.

- **Find state.** Each adapter defines what a mod can change. Browser nodes, Windows UI Automation controls and driver state share a [queryable graph](internal/graph/).
- **Connect behavior.** Turn events into actions across connected apps. [Deliver a command between apps](mods/dino-multiverse/mod.toml), [expose a scoped local API](mods/live-api-bridge/) or [compare two branches of a tab](mods/multiverse-sandbox/).
- **Keep or undo a change.** Compile a supported trace event into a locked mod and replay it locally without calling a model. Undo covers tracked operations. Published messages and external writes can persist. [Rollback limits](DISCLAIMER.md) · [Security](SECURITY.md)

## Quickstart

**Record in Python. Replay in Go.** The [example](examples/quickstart/portable.py) records a switch turning on, disconnects the Python driver, compiles the write and checks it against a Go driver that implements the same node. It runs in a disposable profile.

Run this from a checkout with Go 1.27 and Python 3.10+. On Windows use `python` for `python3`.

```sh
python3 -B examples/quickstart/portable.py
```

Look for `power = false (revision 2)`. The Go driver started at revision 0. The runtime verified the new value after the write and the original value after rollback.

**Go only** · `go run ./cmd/voodoo demo` runs an in-memory rule without opening an app. [Export it or try a different threshold](docs/LOCAL_DEMOS.md#frame-alert).

**No toolchain** · choose **Code → Download ZIP**, extract it and open `docs/index.html` in a browser. You can watch the demos, browse the mod catalog and try the rule builder offline.

### Windows launchers

Use PowerShell in the checkout with Go 1.27 or a local `voodoo.exe`. Review the [requirements and cleanup steps](docs/LOCAL_DEMOS.md) first. Use disposable windows you have permission to modify.

```powershell
# Start with two demo windows. The preview detaches after 15 seconds.
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1
```

<details>
<summary>Choose your own windows or run the other three demos</summary>

Run one command at a time. In the picker, Esc cancels before setup.

```powershell
powershell -STA -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Pick -Seconds 120
powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1
powershell -NoProfile -File .\scripts\demos\demo-dino.ps1 -ChromeDino
```

</details>

## Install

Run `go install ./cmd/voodoo` from the checkout and put your Go bin directory on PATH. Run `voodoo doctor` to check local prerequisites. The CLI runs on Windows, macOS and Linux. App and driver support varies by platform.

<details>
<summary>Install from a published release</summary>

For a release that includes the [installer assets](https://github.com/datphalm/Voodoo/releases), download and inspect the script before running it. The Windows binaries are unsigned.

```powershell
Invoke-WebRequest https://github.com/datphalm/Voodoo/releases/latest/download/install.ps1 -OutFile install.ps1
.\install.ps1
```

```sh
curl -fL https://github.com/datphalm/Voodoo/releases/latest/download/install.sh -o install.sh
sh install.sh
```

[Checksums, manual install and uninstall](packaging/README.md)

</details>

## Connect a coding agent

Add this [MCP server](examples/quickstart/mcp.json) to a client that can find `voodoo` on PATH.

```json
{
  "mcpServers": {
    "voodoo": { "command": "voodoo", "args": ["mcp"] }
  }
}
```

Start with *“Call `inspect_vdp` and list the connected drivers. Make no changes.”* An empty list is normal in a fresh profile. [30 tools](mcp.json) · [MCP recipes](docs/MCP_RECIPES.md) · [Codex configuration](examples/quickstart/config.toml)

## Local drivers

Write a [VDP driver](docs/WRITING_A_DRIVER.md) to expose a new target. [Go](sdk/vdp/go/example/) · [Python](sdk/vdp/python/example.py) · [TypeScript](sdk/vdp/ts/example.mts) · [Rust](sdk/vdp/rust/example.rs) · [C++20](sdk/vdp/cpp/example.cpp) · [Protocol](docs/VDP_V1_SPEC.md)

### Replay a shader

In PowerShell 7 on Windows x64 with Go 1.27, MSYS2 UCRT64 at `C:\msys64\ucrt64`, WARP and `d3dcompiler_47.dll`, run this [DirectX 12 fixture](drivers/gfx/). Read back **red → green → red** as Voodoo replaces the pixel shader and restores the original pipeline.

```powershell
& ./drivers/gfx/build.ps1 -Backend dx12
go run -mod=readonly ./examples/drivers/demo -replay gfx dx12
```

[All driver recipes](docs/LOCAL_DEMOS.md) · [Measured performance](benchmarks/RESULTS.md) · [Recovery tests](scripts/verify-reliability.ps1) · [Local examples](examples/quickstart/)

## Undo and recovery

Use `voodoo undo --mod <id> --app <app>` to remove one mod. Include `--isolated` if you applied it in an isolated profile. Bare `voodoo undo` spans sessions. After an interruption, `voodoo undo --recover` retries pending journal entries. Inspect any failures before continuing. [What can persist](DISCLAIMER.md#rollback-boundaries)

## Contribute

Which two apps would you connect? [Suggest a mod](https://github.com/datphalm/Voodoo/issues/new?template=mod_idea.yml), [write one](CONTRIBUTING.md) or [report a bug](https://github.com/datphalm/Voodoo/issues/new?template=bug_report.yml).

[MIT](LICENSE) © 2026 datphalm · [Changelog](CHANGELOG.md) · [Recording credits](docs/media/README.md)
