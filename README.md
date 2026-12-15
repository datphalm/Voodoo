<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/voodoo-logo-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/voodoo-logo-light.svg" />
  <img src="docs/assets/voodoo-logo-light.svg" alt="voodoo" width="340" />
</picture>

<br />

**Make live apps programmable.**

Rewind a game from Notepad, dock a live preview in your terminal, or share a scratchpad between two VS Code windows. Voodoo connects supported apps through a local Go CLI and MCP server.

[![CI](https://github.com/datphalm/Voodoo/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/datphalm/Voodoo/actions/workflows/ci.yml)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![License MIT](https://img.shields.io/badge/license-MIT-ff784e?style=flat-square)](LICENSE)
[![VDP v1](https://img.shields.io/badge/VDP-v1-475569?style=flat-square)](docs/VDP_V1_SPEC.md)
[![30 MCP tools](https://img.shields.io/badge/MCP-30_tools-334155?style=flat-square)](mcp.json)

[Quickstart](#quickstart) · [Windows demos](#showcases) · [Mods](mods/) · [Coding agents](#connect-a-coding-agent) · [Contribute](#contribute)

<img src="https://github.com/user-attachments/assets/0d861b3d-eeaa-4756-936e-0307ce72291b" alt="chrome://dino/ rewound 3 seconds and controlled live from Windows 11 Notepad" width="960" />

<sub>Rewind <code>chrome://dino/</code> three seconds from GAME OVER, then change gravity, speed and night mode live from Windows 11 Notepad.</sub>

</div>

## Quickstart

**Just want to play?** Choose **Code → Download ZIP**, extract the repository and open `docs/index.html` in a browser. Sunskipper runs in the current tab without a CLI or account.

1. Click **Play demo** and let the rider hit a cactus.
2. Press **Rewind**, turn on **Low gravity** and tap the game or press **Space** to jump.
3. Pause or crash again and choose **Save card** to download a PNG of your run. The image stays on your device.

**Want the Notepad demo in the recording?** Follow the [Chrome + Notepad instructions](#showcases) on Windows.

**Want to run a real rule?** From a checkout with [Go 1.27](https://go.dev/dl/), run this on Windows, macOS or Linux. The first build may download [one dependency](go.mod).

```sh
go run ./cmd/voodoo demo
```

The CLI sends a 24 ms frame through the runtime three times. Only the active rule reports frames at or above 16 ms. This example runs in memory and leaves your apps and profiles untouched.

```text
Before       frame.tick  ->  quiet
Rule on      frame.tick  ->  frame.slow
After undo   frame.tick  ->  quiet
```

Change the threshold and save your first mod to a new directory.

```sh
go run ./cmd/voodoo demo --sample 24 --budget 20 --out frame-budget
go run ./cmd/voodoo verify frame-budget
```

Open `frame-budget/mod.toml` to see the rule. Try a smaller sample with `go run ./cmd/voodoo demo --sample 12`. Use `--json` for observed alert counts.

**Share an experiment.** Open `docs/index.html` in your browser, scroll to the rule builder and change the sliders. **Copy example** gives you a command that reproduces both values without writing files. When the page is served over HTTP, **Copy link** shares just the two slider values.

<details>
<summary>Install from source and check the CLI</summary>

Run `go install ./cmd/voodoo` and put your Go bin directory on PATH. Run `voodoo demo`, then `voodoo doctor`. A redirected report defaults to JSON. Use `voodoo doctor --human` for a checklist in a pipe.

The CLI and MCP server report 2.0.0 in this checkout. See [release status](CHANGELOG.md) before using binary installers. Press `?` in `voodoo top` for help. Run `voodoo studio start` to open the local dashboard with the printed URL and token. Keep the token private.

</details>

## Showcases

Run the [Windows demos](docs/LOCAL_DEMOS.md#four-demos) from a checkout in PowerShell 5.1+. Launchers use a local `voodoo.exe` or build it with Go 1.27. Work in disposable sessions on systems you control. Review the [trust boundaries](SECURITY.md) and [undo limits](DISCLAIMER.md) first.

| Try | Requires | How to stop |
| --- | --- | --- |
| [Rewind](mods/dino-multiverse/) | Chrome + Notepad | Use the scoped undo below |
| [Dock a preview](mods/window-portal/) | Windows DWM | Closes after 15 seconds |
| [Swap effects](mods/canvas-xray-shader/) | Chrome + WebGL2 | Use the scoped undo below |
| [Share a scratchpad](mods/vscode-live-coop/) | VS Code desktop | Ctrl+C or wait two minutes |

### Rewind `chrome://dino/` from Notepad

Launch the [Dino mod](mods/dino-multiverse/) and press **Space** in Chrome. In the new Notepad window, try `gravity 0.25`, `speed 3x` or `night`, one command per line. After a crash, type `rewind` in Notepad or press **R** in Chrome to try the jump again.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-dino.ps1 -ChromeDino
```

To detach, run `.\voodoo.exe undo --mod dino-multiverse --app chrome --isolated`.

### Dock a live window inside Windows Terminal

<details>
<summary>See the live window preview</summary>

<p align="center">
  <img src="https://github.com/user-attachments/assets/bca43b50-0865-4998-947f-d349219ec83d" alt="Live DWM window portal grafted inside Windows Terminal" width="820" />
</p>

</details>

[Window Portal](mods/window-portal/) docks a live DWM thumbnail inside another window. Move or resize the host and the portal follows. The launcher opens two demo windows and detaches the thumbnail after 15 seconds. To use Windows Terminal as the host, pass the source window handle with `-Source` and the terminal window handle with `-Target`.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1
```

To choose your own windows, use the picker. Select the preview first and the host second. **Esc** cancels before any changes. Use **Ctrl+C** to end early.

```powershell
powershell -STA -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Pick -Seconds 120
```

### Switch WebGL2 effects live in Three.js

<details>
<summary>See the shader recording</summary>

<p align="center">
  <img src="https://github.com/user-attachments/assets/461486b4-0225-4d34-8a9b-1498a79cb950" alt="Live WebGL2 X-Ray, CRT, and Wireframe overrides on public threejs.org" width="820" />
</p>

</details>

Try the effects shown on threejs.org in a [local WebGL2 scene](mods/canvas-xray-shader/). The launcher opens it in an isolated Chrome profile. Drag to orbit, then press **1** for X-Ray, **2** for CRT, **3** for Wireframe or **0** for the original view.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1
```

To detach, run `.\voodoo.exe undo --mod canvas-xray-shader --app chrome --isolated`.

### Pair in VS Code without extensions

<details>
<summary>See two cursors editing the scratchpad</summary>

<p align="center">
  <img src="https://github.com/user-attachments/assets/392946a2-ffd2-4933-9dfa-aeccf1be986a" alt="Simultaneous multi-cursor editing across two stock VS Code windows over voodoo relay" width="820" />
</p>

</details>

The [co-op demo](mods/vscode-live-coop/) opens two isolated VS Code windows in a local `voodoo relay` room. Type in either scratchpad to share edits and cursors. Your project files stay separate. Copy anything you want to keep before the two-minute timer expires, or press **Ctrl+C** in PowerShell to end early.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1
```

## How it works

Voodoo gives the CLI, Studio and coding agents a shared view of live state. A local Sidecar keeps live sessions available across commands. Query a node, write at a known revision, then compare snapshots or turn a recorded action into a reusable rule. Replaying a saved local rule needs no model calls.

```mermaid
flowchart LR
  CLI <--> S["Sidecar · graph and event bus"]
  TUI["TUI · voodoo top"] <--> S
  Studio <--> S
  Agent["Coding agent"] <--> MCP["voodoo mcp"] <--> S
  S <--> VDP["VDP v1"] <--> Drivers["Driver processes"]
  S <--> Apps["Browser and desktop adapters"]
```

| Try it locally | What to look for |
| --- | --- |
| [Wish](examples/quickstart/wish.py) | A locked rule and a verified rollback |
| [MCP](examples/quickstart/mcp.py) | A client negotiates stdio and finds the lamp via `inspect_vdp` |
| [Trace, diff and replay](examples/quickstart/debug.py) | A recorded HTTP response drives one write. The trace names the action and the diff shows the value change. |
| [Three VDP drivers](examples/quickstart/vdp.py) | The same revision-checked write in Go, Python and TypeScript |

<details>
<summary>Try the Python lamp and check the rollback</summary>

Run `python3 -B examples/quickstart/wish.py` from this checkout with Go 1.27 and Python 3.10+. On Windows, use `python` instead of `python3`. The example builds the CLI, starts an in-memory lamp and compiles [a six-field wish](examples/quickstart/lamp.json).

The lamp starts off at revision 0. Verification turns it on and rolls the change back. The second reading shows it off again at revision 2. The script prints the generated rule and removes its temporary profile on exit.

</details>

## Write a driver

Follow the [ten-minute walkthrough](docs/WRITING_A_DRIVER.md) or read the [VDP v1 specification](docs/VDP_V1_SPEC.md). Each reference supports query, read, write, rollback and optional event subscriptions. The [shared conformance tests](sdk/vdp/conformance/reference_test.go) run 116 cases per driver.

| SDK | Runnable driver | Requirements |
| --- | --- | --- |
| [Go](sdk/vdp/go/) | [demo --stdio](examples/drivers/demo/) | Go 1.27 |
| [Python](sdk/vdp/python/) | [example_driver.py](sdk/vdp/python/example_driver.py) | Python 3.10+, standard library |
| [TypeScript](sdk/vdp/ts/) | [example_driver.ts](sdk/vdp/ts/example_driver.ts) · [ready-to-run JS](sdk/vdp/ts/example_driver.js) | Node 24+, no runtime packages |

## Connect a coding agent

Merge this entry into an MCP client that accepts JSON, or use the [Codex TOML example](examples/quickstart/config.toml). Use an absolute executable path if the client cannot resolve `voodoo`.

```json
{"mcpServers":{"voodoo":{"command":"voodoo","args":["mcp"]}}}
```

Ask the agent to call `inspect_vdp` with `{}` and list the connected drivers. See [30 tools](mcp.json) and [MCP recipes](docs/MCP_RECIPES.md). Review actions before granting access to real applications.

## Measured performance

[Three-run medians on Windows 11, Intel Core i3-1215U](docs/BENCHMARKS.md) were **186 µs** per VDP stdio read, **365 µs** per authenticated Sidecar HTTP echo and **3.50 ms** per synced journal append. Reusing frame buffers cut write allocations from **288 to 112 B** and read allocations from **320 to 224 B** per frame. Isolated frame timings rose slightly.

## Local drivers

The CLI and eight drivers build for Windows x64, Linux x64 and macOS on Intel or Apple silicon. Live features depend on the host. The [11 fixture recipes](examples/drivers/recipes/) use separate Windows x64 companions. See [build steps, requirements and cleanup](docs/LOCAL_DEMOS.md).

### Replay a shader

On Windows x64 with [the DirectX 12 prerequisites](docs/LOCAL_DEMOS.md#replay-a-shader), verify a red → green → red pixel change in an offscreen renderer.

```powershell
& ./drivers/gfx/build.ps1 -Backend dx12
go run -mod=readonly ./examples/drivers/demo -replay gfx dx12
```

<details>
<summary>Release installers and checksums</summary>

From the checkout, preview the download URL and destination with `sh scripts/install.sh --dry-run` on Linux or macOS, or `.\scripts\install.ps1 -DryRun` in Windows PowerShell.

Use the commands below only after the [release](https://github.com/datphalm/Voodoo/releases) includes the installers, archives and `SHA256SUMS`. Review the [shell](scripts/install.sh) or [PowerShell](scripts/install.ps1) script first. The [distribution guide](packaging/README.md) covers offline installation, checksum verification, removal and package manager manifests.

```sh
curl -fsSL https://github.com/datphalm/Voodoo/releases/latest/download/install.sh | sh
```

```powershell
& ([scriptblock]::Create((Invoke-RestMethod https://github.com/datphalm/Voodoo/releases/latest/download/install.ps1)))
```

</details>

## Contribute

Which two apps would you connect? [Suggest a mod](https://github.com/datphalm/Voodoo/issues/new?template=mod_idea.yml), [report a bug](https://github.com/datphalm/Voodoo/issues/new?template=bug_report.yml) or [contribute an example](CONTRIBUTING.md). A short recording with sample data and a cleanup step helps others reproduce your idea.

## Undo and recovery

Use `voodoo undo --mod <id> --app <app>` to scope cleanup. Bare `voodoo undo` spans sessions. After an interruption, `voodoo undo --recover` retries pending journal entries. A target that disappeared or changed may prevent restoration. Delivered messages and external side effects can survive undo.

[Rollback limits](DISCLAIMER.md) · [Security](SECURITY.md) · [Changelog](CHANGELOG.md) · [CI](.github/workflows/ci.yml)

## License

[MIT](LICENSE) © 2026 datphalm. Third-party components retain their own licenses.
