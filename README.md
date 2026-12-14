<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/voodoo-logo-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/voodoo-logo-light.svg" />
  <img src="docs/assets/voodoo-logo-light.svg" alt="voodoo" width="340" />
</picture>

<br />

**Closed-source software is no longer read-only.**

Treat every running app, game, browser, and terminal on your machine like live, programmable clay. Bend physics, bridge unrelated apps, swap GPU shaders, add multiplayer, or compile AI edits into 0-token mods — and undo everything cleanly.

[![CI](https://img.shields.io/badge/CI-win_%C2%B7_linux_%C2%B7_macos-22C55E?style=flat-square&logo=githubactions&logoColor=white)](.github/workflows/ci.yml)
[![Release](https://img.shields.io/badge/release-v1.0.0-0EA5E9?style=flat-square)](CHANGELOG.md)
[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod)
[![VDP v1](https://img.shields.io/badge/VDP-v1-475569?style=flat-square)](docs/VDP_V1_SPEC.md)
[![MCP](https://img.shields.io/badge/MCP-24_tools-334155?style=flat-square)](mcp.json)

<br />

<img src="https://github.com/user-attachments/assets/0d861b3d-eeaa-4756-936e-0307ce72291b" alt="chrome://dino/ rewound 3 seconds and controlled live from Windows 11 Notepad" width="960" />

<sub>Real <code>chrome://dino/</code> rewound 3 seconds from GAME OVER and tuned live from Windows 11 Notepad (<code>gravity 0.25</code>, <code>speed 3x</code>, <code>night</code>), then cleanly restored with <code>voodoo undo</code>.</sub>

</div>

## What voodoo does

Once software ships, you are normally stuck with whatever the vendor gave you. `voodoo` attaches to live processes through standard OS and browser interfaces and turns your desktop into a scriptable, reversible runtime — without source code, without restarts, and without burning LLM tokens in a loop.

Drive it directly from your shell, connect a coding agent over MCP, or record a live session into a standalone mod that runs at native speed forever. Every mutation writes to a crash-safe write-ahead log so `voodoo undo` puts everything back the way you found it.

## Showcases

### Windows Terminal: dock any live 60fps window inside your shell

<p align="center">
  <img src="https://github.com/user-attachments/assets/bca43b50-0865-4998-947f-d349219ec83d" alt="Live 60fps DWM window portal grafted inside Windows Terminal" width="820" />
</p>

Graft a live, hardware-composited DWM thumbnail of any window directly inside another native app. The portal tracks window movement and resize with zero tearing and detaches cleanly on `voodoo undo local`.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1
# Or graft any two live window handles directly:
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Source <HWND> -Target <HWND>
```

### Three.js: see through 3D scenes and swap WebGL shaders live

<p align="center">
  <img src="https://github.com/user-attachments/assets/461486b4-0225-4d34-8a9b-1498a79cb950" alt="Live WebGL2 X-Ray, CRT, and Wireframe overrides on public threejs.org" width="820" />
</p>

Attach to any public WebGL or WebGL2 site with zero source access and toggle see-through X-Ray (`1`), scanline CRT (`2`), and GPU wireframe (`3`) passes in real time. Press `0` or run `voodoo undo` to restore the original pipeline instantly.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1
# Or attach directly to an isolated Chrome tab:
.\voodoo.exe apply .\mods\canvas-xray-shader --app chrome --isolated
```

### VS Code: real-time multiplayer with zero extensions

<p align="center">
  <img src="https://github.com/user-attachments/assets/392946a2-ffd2-4933-9dfa-aeccf1be986a" alt="Simultaneous multi-cursor editing across two stock VS Code windows over voodoo relay" width="820" />
</p>

Connect stock desktop editors over an authenticated `voodoo relay` room for simultaneous editing and live peer cursors — zero extensions, zero cloud logins. Running `voodoo undo` removes every overlay cleanly.

```powershell
.\voodoo.exe relay serve
.\voodoo.exe relay join --url <relay-url> --code <6-char-code> --room <room>
```

To try a one-command local co-op demo out of the box, run `powershell -NoProfile -File .\scripts\demos\demo-notepad-coop.ps1`.

## What you can actually pull off

- **`git branch` and time-travel live apps.** Snapshot running state across DOM, JS globals, storage, IndexedDB, and WASM; experiment freely, `diff` what changed, and `checkout` back in time.
- **Wire apps together that were never meant to meet.** Control a Chrome game's physics from Windows Notepad, pipe Discord events into Obsidian, or dock any live 60fps window straight inside Windows Terminal.
- **Drop multiplayer onto single-player software.** Turn stock VS Code, Notepad, or Obsidian into live multi-cursor workspaces over `voodoo relay` — zero extensions, zero cloud logins.
- **Reach straight into the GPU and binary wire.** Inject see-through X-Ray, CRT, and wireframe shaders onto public WebGL sites, or intercept and instrument live WASM and Protobuf/MessagePack streams without source code.
- **Let AI build a mod once, then fire the AI.** Drive an app with Claude Code, Cursor, Codex, or Gemini CLI over MCP (24 tools), record the Causal Trace, and compile it into a repeatable `mod.toml` (`voodoo wish compile --from-trace`) that runs forever at **0 tokens**.
- **Bridge your physical machine into any window.** Stream live Windows audio (WASAPI), Android devices (ADB), system telemetry, or clipboard and file events directly into running apps through standalone VDP drivers — with crash-safe WAL rollback (`voodoo undo --recover`) if anything goes sideways.

## Get started

Requires Go 1.27 (or a prebuilt binary). Browser commands default to `--isolated` profiles so your personal sessions stay untouched.

```powershell
go build -o voodoo.exe ./cmd/voodoo
.\voodoo.exe scan
powershell -NoProfile -File .\scripts\demos\demo-dino.ps1 -ChromeDino
.\voodoo.exe undo
```

To expose `voodoo` to Claude Code, Cursor, Codex, or Gemini CLI over MCP (24 tools), add it to your client's MCP config (see [`mcp.json`](mcp.json)):

```json
{
  "mcpServers": {
    "voodoo": {
      "command": "voodoo",
      "args": ["mcp"]
    }
  }
}
```

## How voodoo works

1. **Attach** to live Chromium, Electron, or native desktop targets via loopback CDP, Win32 UIA, Linux AT-SPI, macOS Accessibility, or DWM.
2. **Mutate or bridge** live DOM/CSS, state branches, WebGL shaders, WASM/Protobuf streams, or cross-app events through a local loopback Sidecar.
3. **Graduate to 0 tokens** by compiling a recorded Causal Trace into a locked `mod.toml` package that runs natively with zero model calls.
4. **Undo cleanly** at any point — `voodoo undo` unwinds HMAC/CRC32 WAL receipts in reverse order, and `voodoo undo --recover` restores tracked state after an abrupt crash.

## Also in the box

- **Single static binary.** Builds with `CGO_ENABLED=0` across Windows, Linux, and macOS with one external Go dependency ([`github.com/coder/websocket`](go.mod)) and isolated browser profiles by default.
- **13 built-in showcase mods.** Ready-to-run examples in [`mods/`](mods/) covering time-rewind ([`dino-multiverse`](mods/dino-multiverse)), live shaders ([`canvas-xray-shader`](mods/canvas-xray-shader)), DWM portals ([`window-portal`](mods/window-portal)), co-op editing ([`notepad-multiplayer`](mods/notepad-multiplayer), [`obsidian-live-coop`](mods/obsidian-live-coop)), cross-app bridges ([`discord-obsidian-fusion`](mods/discord-obsidian-fusion)), state branching ([`multiverse-sandbox`](mods/multiverse-sandbox)), and loopback HTTP gateways ([`live-api-bridge`](mods/live-api-bridge)).
- **VDP v1 drivers & 5 zero-dependency SDKs.** Four standalone drivers (`android`, `audio`, `fsclip`, `sysmon`) and SDKs in Go, TypeScript, Python, Rust, and C++ validated by [`sdk/vdp/conformance`](sdk/vdp/conformance) against [`docs/VDP_V1_SPEC.md`](docs/VDP_V1_SPEC.md).
- **Verified local benchmarks.** Reproducible 3-run median numbers (`~4 µs` graph selector, `~0.7 µs` WASM and Protobuf decode, `~2.8 ms` synced WAL append and recovery) in [`benchmarks/RESULTS.md`](benchmarks/RESULTS.md).

## Documentation

- [`docs/VDP_V1_SPEC.md`](docs/VDP_V1_SPEC.md) — VDP v1 wire protocol, framing, and driver contract
- [`benchmarks/RESULTS.md`](benchmarks/RESULTS.md) — 3-run median benchmark harness results and methodology
- [`scripts/demos/`](scripts/demos/) — one-command PowerShell demo launchers
- [`mcp.json`](mcp.json) — MCP server configuration for coding agents
- [`CHANGELOG.md`](CHANGELOG.md) — release history
- [`SECURITY.md`](SECURITY.md) — security model and loopback trust boundaries
- [`DISCLAIMER.md`](DISCLAIMER.md) — scope and rollback boundaries

## Disclaimer

`voodoo` uses standard, documented OS and browser interfaces only (loopback CDP, Win32 UIA, AT-SPI, macOS Accessibility, DWM thumbnails, and WASAPI). It is intended for lawful development, accessibility, instrumentation, and research on software and data you own or have permission to modify. Review [`DISCLAIMER.md`](DISCLAIMER.md) and [`SECURITY.md`](SECURITY.md) before attaching to live application data.
