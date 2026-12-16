<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/voodoo-logo-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/voodoo-logo-light.svg" />
  <img src="docs/assets/voodoo-logo-light.svg" alt="voodoo" width="340" />
</picture>

<br />

**Closed-source software is no longer read-only.**

**Mod anything.** Fork a running app’s state. Swap GPU shaders between frames. Give an editor multiplayer. Turn an action you recorded into a local rule.

[![CI](https://img.shields.io/badge/CI-win_%C2%B7_linux_%C2%B7_macos-22C55E?style=flat-square&logo=githubactions&logoColor=white)](.github/workflows/ci.yml)
[![CLI and MCP 2.0.0](https://img.shields.io/badge/CLI_%26_MCP-2.0.0-0EA5E9?style=flat-square)](CHANGELOG.md)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![VDP v1](https://img.shields.io/badge/VDP-v1-475569?style=flat-square)](docs/VDP_V1_SPEC.md)
[![30 MCP tools](https://img.shields.io/badge/MCP-30_tools-334155?style=flat-square)](mcp.json)

[Showcases](#showcases) · [Quickstart](#60-second-quickstart) · [17 mods](mods/) · [Driver guide](docs/WRITING_A_DRIVER.md) · [Benchmarks](docs/BENCHMARKS.md) · <a href="README.vi.md">Tiếng Việt</a>

<br />

<a href="docs/LOCAL_DEMOS.md#rift"><img src="docs/media/rift.webp" alt="One Blender window. Voodoo merges a 360° bend with a night palette, then refuses a conflicting edit and leaves the angle at −180°." width="960" /></a>

<sub><b>One city, two branches.</b> One rolls 562 buildings into a ring. The other turns on the lights. <code>voodoo branch merge orbit</code> brings both edits into the same live Blender mesh. <a href="docs/LOCAL_DEMOS.md#rift">Try Rift</a> · <a href="docs/media/README.md#rift">Recording notes</a></sub>

</div>

Voodoo is a local runtime for changing how software behaves while it runs. Drivers expose what you can read, write and watch. The CLI, Studio and your coding agent share a live graph through the Sidecar. Pick which properties to track, try different edits, inspect the diff and merge the changes that fit together.

**Try branching in Blender.** From the checkout root with Blender 4.5 LTS, Python 3.10+ and Go 1.27, run

```sh
python -B scripts/demos/rift.py
```

When the city curls into a ring, type `checkout night`, then `checkout orbit`. Use `checkout fusion` to get both edits back. Try `--selection` to [merge two edits to the default cube or work on your own mesh](examples/drivers/blender/).

[Try Rift without Blender](examples/rift/). Build one offline HTML file with Go and Python. Drag a divider between branches, fly along the river or bring your own OBJ and export a PLY.

<details>
<summary>Hide a photograph and a signature in sound</summary>

<p align="center">
<a href="docs/LOCAL_DEMOS.md#gravity"><img src="docs/media/gravity.webp" alt="The Moon falls out of Chrome into a VS Code text file. Saving it puts the Moon and the typed signature VOODOO into a spectrogram." width="880" /></a>

<sub><b>Chrome → VS Code → WAV.</b> Open just the sound file in FFmpeg and you can still see the Moon and the name you typed. <a href="docs/LOCAL_DEMOS.md#gravity">Try Gravity</a> · <a href="docs/media/README.md#gravity">Recording and credits</a></sub>
</p>

**Try it with your own picture.** On Windows, use Chrome, VS Code, Python 3.10+ and Go 1.27. Run this from the checkout root. The first run downloads a NASA photo and opens two isolated windows.

```powershell
python -B scripts/demos/gravity.py
```

Click the photo, then click the VS Code editor. Press Ctrl+Home, type your name on line one and save. Change the name and save again. [Use your own photo or check the WAV with FFmpeg](docs/LOCAL_DEMOS.md#gravity). To try just the sound step, open [docs/gravity.html](docs/gravity.html) locally.

</details>

<details>
<summary>Turn a drawing into a 3D city animation</summary>

<p align="center">
<a href="docs/LOCAL_DEMOS.md#scene-director"><img src="docs/media/scene-director.webp" alt="In the same Chrome tab, 60,000 points from a city follow a Notepad drawing. Changing the hash marks makes the face smile and wink." width="880" /></a>

<sub><b>Notepad → Chrome.</b> Draw with <code>#</code> and <code>.</code> Voodoo rearranges 60,000 points sampled from the buildings into your drawing. <a href="docs/media/README.md#credits">Littlest Tokyo by Glen Fox · CC BY 4.0</a></sub>
</p>

Try [Scene Director](mods/scene-director/mod.js) on Windows with Chrome, WebGL 2, Go 1.27 and Python 3.10+. The first run downloads about 7 MB from Three.js r187, checks the hashes and opens the unmodified example in a fresh Chrome profile.

```powershell
python -B scripts/demos/scene_director.py --notepad
```

In the new Notepad document, type `wire`, `dust` and `heart` on separate lines. Then replace the whole document with [a 7 × 7 drawing](docs/LOCAL_DEMOS.md#scene-director). Swap rows 5 and 7 of the drawing to make the city smile. Press Enter in the terminal to remove the mod.

</details>

## Showcases

Click a preview to play the original silent recording via jsDelivr or [open the four files on GitHub](docs/media/README.md#what-you-see). Run the [Windows demos](docs/LOCAL_DEMOS.md#four-demos) from the checkout root with PowerShell 5.1+ and Go 1.27 or a local `voodoo.exe`. Use disposable windows you have permission to modify.

### Dock a live window inside Windows Terminal

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4"><img src="docs/media/window-portal.webp" alt="The same radar sweeps in its window and in the corner of Terminal as the host moves." width="820" /></a>
</p>

The radar is a separate window. Drag Terminal and the live preview follows it. Undo releases the Windows DWM thumbnail and leaves the radar running.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/02-window-portal.mp4">Play recording</a> · <a href="mods/window-portal/">Mod source</a> · <a href="docs/LOCAL_DEMOS.md#2-dock-a-live-window">Setup and cleanup</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1
```

The demo creates two windows and detaches after 15 seconds. To pick your own source and host, run the following command.

```powershell
powershell -STA -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Pick -Seconds 120
```

### Switch WebGL2 effects live in Three.js

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4"><img src="docs/media/webgl.webp" alt="One rotating city changes from solid to X-ray, CRT and wireframe." width="820" /></a>
</p>

Look through the buildings, switch to a CRT display, then strip the scene down to its wireframe. The recording uses Littlest Tokyo. The launcher uses a small local scene so you can try all four views offline.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/01-webgl.mp4">Play recording</a> · <a href="mods/canvas-xray-shader/">Mod source</a> · <a href="docs/LOCAL_DEMOS.md#3-switch-webgl-passes">Setup and cleanup</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1
```

### Pair in VS Code without extensions

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4"><img src="docs/media/vscode.webp" alt="Two live cursors move and both VS Code windows receive the same edits." width="820" /></a>
</p>

Two workbenches, extensions disabled. A local relay carries edits and cursor positions in both directions. The launcher uses temporary scratchpads. Copy anything you want to keep before the two-minute timer expires.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/03-vscode.mp4">Play recording</a> · <a href="mods/vscode-live-coop/">Mod source</a> · <a href="docs/LOCAL_DEMOS.md#4-pair-in-vs-code-without-extensions">Setup and cleanup</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1
```

### Control Chrome from Notepad

<p align="center">
  <a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4"><img src="docs/media/notepad-chrome.webp" alt="The Chrome runner changes speed and switches to night when the selected document changes." width="820" /></a>
</p>

Press **Space** in the isolated Chrome window. Type `night` on a new line in the designated Notepad document. The sky changes while your cursor stays in Notepad. Try `gravity 0.25` or `speed 3x`.

<a href="https://cdn.jsdelivr.net/gh/datphalm/Voodoo@c94a22fa7540f21b53e8417fee16391b67ebe8b5/docs/media/clips/04-notepad-chrome.mp4">Play recording</a> · <a href="mods/dino-multiverse/">Mod source</a> · <a href="docs/LOCAL_DEMOS.md#1-control-chrome-from-notepad">Setup and cleanup</a>

```powershell
powershell -NoProfile -File .\scripts\demos\demo-dino.ps1 -ChromeDino
```

Detach with `.\voodoo.exe undo --mod dino-multiverse --app chrome --isolated`.

## 60-second quickstart

From a checkout with Go 1.27, try the same event before, during and after a mod. No desktop app is required. The first build may download [one Go module](go.mod).

```sh
go run ./cmd/voodoo demo
```

A 24 ms frame triggers an alert only while the 16 ms rule is active. [Change the threshold or export the mod](docs/LOCAL_DEMOS.md#frame-alert).

With Python 3.10+, try [recording a write on a Python driver and replaying it on a Go driver](examples/quickstart/portable.py). Use `python` on Windows.

```sh
python3 -B examples/quickstart/portable.py
```

Look for `power = false (revision 2)`. The first write turned the test lamp on. Rollback turned it off. Both drivers expose the same writable node, so the compiled rule can run locally without a model call.

No toolchain? Extract **Code → Download ZIP** and open `docs/index.html`. The recordings, mod catalog and rule builder work offline.

## How it works

```mermaid
flowchart LR
  CLI <--> S["Sidecar · graph and event bus"]
  TUI["TUI · voodoo top"] <--> S
  Studio <--> S
  Agent["Coding agent"] <--> MCP["voodoo mcp"] <--> S
  S <--> VDP["VDP v1"] <--> Drivers["Driver processes"]
  S <--> Apps["Browser and desktop adapters"]
```

Here is the actual [Window Portal rule](mods/window-portal/mod.toml) that places the thumbnail. The launcher selects the two windows. Windows draws the live image.

```toml
[rules.preview]
trigger = "apply"
action = "graft.attach"
args = '{"destination":{"left":8,"top":40,"right":344,"bottom":229},"fit":"cover","clientOnly":true,"opacity":255}'
```

In [Rift](scripts/demos/rift.py), the [Blender driver](examples/drivers/blender/live.py) reads the bend angle and material colors of a single mesh. The [branch engine](internal/branch/branch.go) compares both branches with their common ancestor. Two different edits to the angle cause a conflict before any write. On checkout, [Voodoo reads the properties back](internal/diff/cells.go) to verify the result.

The same event bus carries a [drawing from the selected editor](internal/session/commands.go) to a [Three.js mod](mods/scene-director/mod.js). The mod samples the scene’s triangles and moves the points on the GPU. The target page ships with neither the command parser nor the effect.

| Try it locally | What to look for |
| --- | --- |
| [Wish](examples/quickstart/wish.py) | A locked rule and a verified rollback |
| [MCP](examples/quickstart/mcp.py) | A client negotiates stdio and finds the lamp via `inspect_vdp` |
| [Trace, diff and replay](examples/quickstart/debug.py) | A recorded HTTP response drives one write. The trace names the action and the diff shows the value change. |
| [Three VDP drivers](examples/quickstart/vdp.py) | The same revision-checked write in Go, Python and TypeScript |

## Write a driver

Follow the [ten-minute walkthrough](docs/WRITING_A_DRIVER.md) or read the [VDP v1 specification](docs/VDP_V1_SPEC.md). Each reference supports query, read, write, rollback and optional event subscriptions. The [shared conformance tests](sdk/vdp/conformance/reference_test.go) run 116 cases per driver.

| SDK | Runnable driver | Requirements |
| --- | --- | --- |
| [Go](sdk/vdp/go/) | [demo --stdio](examples/drivers/demo/) | Go 1.27 |
| [Python](sdk/vdp/python/) | [example_driver.py](sdk/vdp/python/example_driver.py) | Python 3.10+, standard library |
| [TypeScript](sdk/vdp/ts/) | [example_driver.ts](sdk/vdp/ts/example_driver.ts) · [ready-to-run JS](sdk/vdp/ts/example_driver.js) | Node 24+, no runtime packages |

Also see the [Rust](sdk/vdp/rust/example.rs) and [C++20](sdk/vdp/cpp/example.cpp) SDK examples.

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

## Measured performance

[Three-run medians on Windows 11, Intel Core i3-1215U](docs/BENCHMARKS.md) were **186 µs** per VDP stdio read, **365 µs** per authenticated Sidecar HTTP echo and **3.50 ms** per synced journal append. Reusing frame buffers cut write allocations from **288 to 112 B** and read allocations from **320 to 224 B** per frame. Isolated frame timings rose slightly.

## Local drivers

The CLI and eight drivers build for Windows x64, Linux x64 and macOS on Intel or Apple silicon. Live features depend on the host. The [11 fixture recipes](examples/drivers/recipes/) use separate Windows x64 companions. See [build steps, requirements and cleanup](docs/LOCAL_DEMOS.md).

### Replay a shader

In PowerShell 7 on Windows x64 with Go 1.27, MSYS2 UCRT64 at `C:\msys64\ucrt64`, WARP and `d3dcompiler_47.dll`, run this [DirectX 12 fixture](drivers/gfx/). Read back **red → green → red** as Voodoo replaces the pixel shader and restores the original pipeline.

```powershell
& ./drivers/gfx/build.ps1 -Backend dx12
go run -mod=readonly ./examples/drivers/demo -replay gfx dx12
```

[All driver recipes](docs/LOCAL_DEMOS.md) · [Measured performance](benchmarks/RESULTS.md) · [Recovery tests](scripts/verify-reliability.ps1) · [Local examples](examples/quickstart/)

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

## Undo and recovery

Use `voodoo undo --mod <id> --app <app>` to remove one mod. Include `--isolated` if you applied it in an isolated profile. Bare `voodoo undo` spans sessions. After an interruption, `voodoo undo --recover` retries pending journal entries. Inspect any failures before continuing. [What can persist](DISCLAIMER.md#rollback-boundaries)

## Contribute

What would you change about an app you use every day? [Suggest a mod](https://github.com/datphalm/Voodoo/issues/new?template=mod_idea.yml), [write one](CONTRIBUTING.md) or [report a bug](https://github.com/datphalm/Voodoo/issues/new?template=bug_report.yml).

[MIT](LICENSE) © 2026 datphalm · [Changelog](CHANGELOG.md) · [Recording credits](docs/media/README.md)
