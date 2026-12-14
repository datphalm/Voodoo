# voodoo — *The runtime is yours.*

[![Go 1.27](https://img.shields.io/badge/Go-1.27-00ADD8?logo=go&logoColor=white)](go.mod)
[![CGO_ENABLED=0](https://img.shields.io/badge/pure_Go-CGO__ENABLED%3D0-2D6A4F)](cmd/voodoo)
[![VDP v1](https://img.shields.io/badge/protocol-VDP_v1-6B4C9A)](docs/VDP_V1_SPEC.md)
[![24 MCP Tools](https://img.shields.io/badge/MCP-24_tools-1F2937)](mcp.json)
[![Platforms](https://img.shields.io/badge/platforms-Windows_%C2%B7_Linux_%C2%B7_macOS-4B5563)](.github/workflows/ci.yml)

**Single-binary runtime observability, instrumentation, and state orchestration for live apps.** Rewind Chrome Dino 3 seconds and drive it live from Windows Notepad, turn Notepad into a multiplayer editor with a DWM presence overlay, dock live DWM window portals across apps, compile 0-token Wish mods from Causal Traces, and unwind everything with crash-safe HMAC/CRC32 WAL `voodoo undo`.

One `CGO_ENABLED=0` Go executable with a single external dependency (`github.com/coder/websocket`). No `node_modules`, no kernel drivers, no process-memory injection.

## Demo Reels

| Reel | What happens | One-command launcher (PS 5.1 & `pwsh`) |
| --- | --- | --- |
| <!-- VIDEO_SLOT_1: Dino Multiverse + Notepad command bridge --> **`[Video Slot 1]`** Time-Rewind Dino + Notepad Bridge | Crash Chrome Dino or the Canyon Runner fixture, rewind 3s along recorded trajectory, and send `speed 3x` / `gravity 0.4` / `night` / `bird` / `rewind` from Notepad over UIA + `voodoo.bus`. | `powershell -NoProfile -File .\scripts\demos\demo-dino.ps1` |
| <!-- VIDEO_SLOT_2: Notepad Multiplayer + DWM Window Portal --> **`[Video Slot 2]`** Multiplayer Notepad + DWM Window Portal | Synchronize a scoped Notepad document over a local WebSocket relay with live click-through DWM presence cursors, or dock a live-cropped DWM thumbnail portal that tracks move/resize. | `powershell -NoProfile -File .\scripts\demos\demo-notepad-coop.ps1`<br>`powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1` |
| <!-- VIDEO_SLOT_3: Studio v2 + Shader Lab + 0-Token Wish --> **`[Video Slot 3]`** Studio v2 + Shader Lab + 0-Token Wish | Record a Causal Trace, compile a locked 0-token Wish mod, inspect/toggle WebGL & 2D canvas X-Ray/CRT/wireframe passes, and launch the 9-panel Studio v2 UI. | `powershell -NoProfile -File .\scripts\demos\demo-studio-wish.ps1`<br>`powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1 -Studio` |

## Why voodoo

| Capability | Playwright / DevTools MCP | Windhawk | universal-modder | **voodoo** |
| --- | --- | --- | --- | --- |
| Target surface | Browser pages only | Win32 DLL hooks | Game / app scripts | **Chromium, Electron, Win32 UIA, DWM, WASAPI, ADB, fsclip, sysmon** |
| Live reversible state & time travel | Manual scripts | Restart / unload hook | Per-mod custom | **Built-in `branch` / `diff` across globals, storage, IndexedDB, WASM & VDP cells** |
| Binary wire & shader tooling | Raw inspect only | None | Engine-specific | **Lossless WASM & Protobuf/MsgPack rewrite + live WebGL/2D shader passes** |
| Agent-to-automation graduation | Re-runs LLM each time | N/A | N/A | **Causal Trace -> locked 0-token Wish `mod.toml`** |
| Crash-safe rollback | Browser close | Unhook DLL | Manual backups | **HMAC/CRC32 WAL receipts + `voodoo undo --recover`** |
| Cross-app & multiplayer bus | None | None | None | **`voodoo.bus` + scoped `wss://` relay rooms + DWM portals** |
| Deployment footprint | Node + browser bundle | Native C++ + service | Varies | **1 pure-Go binary (`CGO_ENABLED=0`) + 5 zero-dep VDP SDKs** |

## 30-Second Quickstart

Requires Go 1.27 (or a release binary) and Windows PowerShell 5.1 / `pwsh`. Runs on dedicated `--isolated` profiles so personal browsers stay untouched.

```powershell
go build -o voodoo.exe ./cmd/voodoo
.\voodoo.exe scan
powershell -NoProfile -File .\scripts\demos\demo-studio-wish.ps1
.\voodoo.exe top --once
.\voodoo.exe undo
```

`voodoo undo <mod|app>` removes a scoped mod or workspace. Bare `voodoo undo` rolls back every managed resource and stops the Sidecar. Use `voodoo undo --recover` after an abrupt crash or power loss.

<details>
<summary>Full CLI Command Catalog</summary>

| Domain | Commands |
| --- | --- |
| Target & Sidecar | `scan`, `attach`, `inspect`, `clone`, `sidecar start/stop/status`, `version` |
| Mods & Supervisor | `inject`, `apply`, `heal`, `watch start/status/remove/stop`, `undo [--recover]` |
| Packages | `init`, `pack [--refresh-lock]`, `verify [--sha256]`, `pull` |
| Graph & Accessibility | `graph query/read/write/invoke/watch`, `uia tree/query/invoke/set-value/toggle/select/remove-from-selection` |
| Drivers & Telemetry | `vdp connect/list/disconnect`, `top [--once]`, `bench [--n] [--runs] [--out]`, `doctor [--out]` |
| State & Time Travel | `diff capture/compare/drop`, `branch list/fork/checkout/checkpoint/rewind/diff/merge` |
| Trace, Wish & Binary | `trace start/snapshot/stop [--format mermaid]`, `wish compile [--from-trace]/verify`, `wasm inspect/export-memory/set-global/count/restore`, `proto inspect/edit` |
| Shaders & Windowing | `shader install [--reload]/inspect/patch/undo`, `layer attach/list/detach`, `graft attach/list/detach`, `ghost click/key/text` |
| Network, Relay & UI | `replay record/serve/stop`, `expose start/status/stop`, `relay serve/join/leave/status`, `studio start/status/stop`, `mcp` |

</details>

## MCP Integration (24 Tools)

Copy [mcp.json](mcp.json) into Claude Code, Codex, Cursor, or Gemini CLI and adjust the executable path:

```json
{
  "mcpServers": {
    "voodoo": {
      "command": "C:\\dev\\voodoo\\voodoo.exe",
      "args": ["mcp"]
    }
  }
}
```

| Group | Tools |
| --- | --- |
| App & mod control | `scan_apps`, `attach_app`, `inspect_runtime`, `eval_in_app`, `apply_mod`, `heal_mod`, `rollback_mod`, `manage_intercepts` |
| Graph, VDP & state | `query_graph`, `inspect_vdp`, `diff_state`, `manage_branches` |
| Binary, expose & Wish | `inspect_wire`, `inspect_wasm`, `manage_expose`, `compile_wish` |
| Studio & diagnostics | `studio_status`, `doctor_report` |
| v1.0 observability & lifecycle | `capture_trace`, `inspect_shaders`, `uia_action`, `manage_watch`, `manage_packages`, `compile_blueprint` |

The first 18 tool schemas match `v0.3.0` byte-for-byte for backwards compatibility.

## Architecture

```mermaid
flowchart LR
    CLI["CLI / MCP (24 tools)"] --> SC["Sidecar Daemon (loopback)"]
    TUI["voodoo top TUI"] --> SC
    ST["Studio v2 (9 panels)"] --> SC
    SC --> WAL["HMAC/CRC32 WAL + Rollback"]
    SC --> GR["Unified Semantic Graph"]
    SC --> TR["Causal Trace -> 0-token Wish"]
    SC --> BR["Branch / Diff / Time Travel"]
    SC --> CDP["Chromium / Electron (CDP)"]
    SC --> UIA["Win32 UIA / AT-SPI / AX"]
    SC --> DWM["DWM Layer & Portal"]
    SC --> VDP["VDP v1 (stdio / Named Pipe / Unix socket)"]
    VDP --> D1["android / audio / fsclip / sysmon"]
```

## Real Local Benchmarks

Measured with `voodoo bench --n 1000 --runs 3` (3-run median, `go1.27.4`, `windows/amd64`, `GOMAXPROCS=8`). Full report and methodology: [benchmarks/RESULTS.md](benchmarks/RESULTS.md).

| Operation | Median |
| --- | ---: |
| Graph selector · 128 nodes | `4050.1 ns/op` |
| Stack transform · 3 / 5 / 10 mods | `1498.8` / `2286.7` / `4628.9 ns/op` |
| Stack remove + reinstall · middle of 5 | `2509.6 ns/op` |
| Branch checkout · 64 globals | `30911.8 ns/op` |
| Branch diff · 1 of 64 changed | `10123.7 ns/op` |
| WASM decode · 1 function | `673.4 ns/op` |
| WASM instrument + restore · 1 counter | `3309.5 ns/op` |
| Protobuf lossless round trip · 3 fields | `664.0 ns/op` |
| Trace snapshot + correlate · 96 events | `9756.1 ns/op` |
| Wish verify + dispatch · in process | `16569.3 ns/op` |
| Expose dispatch · loopback HTTP | `86580.6 ns/op` |
| WAL append + recover · 1 synced claim | `2775164.2 ns/op` |

Baselines recorded in the same report: JSON polling decode + selector `100746.1 ns/op`, 640×360 PNG encode `3949504.4 ns/op`.

## Showcase Mods (13)

| Mod | Highlights |
| --- | --- |
| [dino-multiverse](mods/dino-multiverse) | 3s trajectory rewind + live Notepad command bridge for Chrome Dino & Canyon Runner |
| [notepad-multiplayer](mods/notepad-multiplayer) | Scoped Notepad document sync + DWM presence overlay via local WebSocket relay |
| [canvas-xray-shader](mods/canvas-xray-shader) | Reversible WebGL & 2D canvas X-Ray, CRT, wireframe passes & live uniform sliders |
| [window-portal](mods/window-portal) | Live-cropped DWM thumbnail portal tracking target move/resize with clean teardown |
| [cross-app-graft](mods/cross-app-graft) | DWM preview + WASM & Protobuf interception + two-peer room count sync |
| [live-api-bridge](mods/live-api-bridge) | Authenticated loopback OpenAPI/HTTP gateway projecting graph state and bus topics |
| [multiverse-sandbox](mods/multiverse-sandbox) | Side-by-side branch comparison across globals and `localStorage` |
| [obsidian-live-coop](mods/obsidian-live-coop) | Real-time co-op editing inside Obsidian |
| [discord-obsidian-fusion](mods/discord-obsidian-fusion) | Cross-app event bridge between Discord and Obsidian |
| [time-sandbox](mods/time-sandbox) | Deterministic clock / timer control and rollback |
| [cursor-party](mods/cursor-party) | Shared live cursors across room peers |
| [canvas-companion](mods/canvas-companion) | Lightweight Canvas HUD and state companion |
| [telemetry-shield](mods/telemetry-shield) | Scoped Fetch/WS interception rule example |

## VDP v1 Drivers & 5-Language SDKs

Length-prefixed (4-byte LE, 1 MiB max) JSON-RPC 2.0 over stdio, Windows Named Pipes, or Unix domain sockets. Full contract and wire test vectors: [docs/VDP_V1_SPEC.md](docs/VDP_V1_SPEC.md).

**4 standalone drivers** (`go build ./cmd/voodoo-driver-<name>`):

- `voodoo-driver-android` — scoped ADB device inventory and receipt-backed UIAutomator actions
- `voodoo-driver-audio` — live Windows WASAPI render sessions, volume/mute rollback, COM ref-counted lifecycle
- `voodoo-driver-fsclip` — scoped file & clipboard watch/write cells with WAL-backed crash recovery
- `voodoo-driver-sysmon` — live Windows process, foreground focus, and TCP connection telemetry

**5 zero-dependency SDKs** (validated by [sdk/vdp/conformance](sdk/vdp/conformance)):

| Language | SDK | Example |
| --- | --- | --- |
| Go | [sdk/vdp/go/vdp.go](sdk/vdp/go/vdp.go) | [sdk/vdp/go/example/main.go](sdk/vdp/go/example/main.go) |
| TypeScript | [sdk/vdp/ts/vdp.mts](sdk/vdp/ts/vdp.mts) | [sdk/vdp/ts/example.mts](sdk/vdp/ts/example.mts) |
| Python | [sdk/vdp/python/vdp.py](sdk/vdp/python/vdp.py) | [sdk/vdp/python/example.py](sdk/vdp/python/example.py) |
| Rust | [sdk/vdp/rust/vdp.rs](sdk/vdp/rust/vdp.rs) | [sdk/vdp/rust/example.rs](sdk/vdp/rust/example.rs) |
| C++ | [sdk/vdp/cpp/vdp.hpp](sdk/vdp/cpp/vdp.hpp) | [sdk/vdp/cpp/example.cpp](sdk/vdp/cpp/example.cpp) |

## Neutral Systems Engineering Boundary

`voodoo` uses documented OS and browser interfaces only: loopback CDP (`127.0.0.1`), OS accessibility APIs (Win32 UIA, AT-SPI, macOS AX), DWM thumbnails, WASAPI, authenticated loopback HTTP/WS, and reversible `.orig.bak`-backed file/ASAR operations. It never uses `PROCESS_VM_READ`, indirect syscalls, ETW/AMSI patching, or evasion techniques. Review [SECURITY.md](SECURITY.md) for trust boundaries and [DISCLAIMER.md](DISCLAIMER.md) for rollback limits before attaching to real application data.
