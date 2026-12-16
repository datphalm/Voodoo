# Changelog

## Unreleased

- Voodoo is available under the [MIT license](LICENSE). The offline playground, native bundles and package templates now carry that license.
- Window Portal can now pick a source and host with `-Pick`. Esc cancels before any setup. The picker leaves an existing overlay alone.
- Run `voodoo demo` to try an in-memory frame alert on Windows, Linux or macOS. Customize the threshold, export a locked mod with `--out` or inspect observed counts with `--json`.
- [The offline playground](site/README.md) now includes [four original recordings](docs/media/README.md), a Scene Director drawing editor, a rule builder that produces the same manifest as the CLI, a searchable mod gallery and a developer reference. The release workflow packages it separately as `playground.zip`.
- Record a Python driver write, compile it offline and verify replay and rollback with Go in [the portable example](examples/quickstart/portable.py).
- Share rule settings with a link on the web or a command when offline.
- Added [contribution guidance](CONTRIBUTING.md) and GitHub forms for bug reports and mod ideas.
- The CLI and MCP server now report 2.0.0. Drivers continue to speak VDP v1. The [driver guide](docs/WRITING_A_DRIVER.md) and [five local examples](examples/quickstart/) cover reversible writes, events, MCP, tracing and replay.
- `voodoo doctor` checks PATH, installation receipts and access to the data directory. Redirected output stays JSON. Use `--human` for a checklist in a pipe.
- Press `?` in `voodoo top` for keyboard help. Use the arrow keys with the Studio navigation focused to switch panels.
- Small VDP frames reuse cleared scratch buffers. [Benchmark results](docs/BENCHMARKS.md) include allocation counts, measured latency and reproduction commands.
- The release workflow builds the CLI and eight Go drivers for Windows x64, Linux x64 and both Intel and Apple silicon Macs. It keeps individual executable downloads and adds a ZIP or tar archive per platform. The [local fixtures](README.md#local-drivers) require separate Windows x64 builds.
- Added [11 local recipes](examples/drivers/recipes/) for the native, graphics, VM and network drivers. A successful local apply returns a single-use undo handle. Six additional MCP tools work with the native score fixture.
- DirectX 12 now renders offscreen with WARP, compiles HLSL at runtime and restores the original pipeline on undo. The graphics driver also supports DirectX 11, OpenGL and Vulkan test renderers.
- Added atomic field updates and `vm.watch` notifications across JVM, CPython 3.14, CoreCLR and the reduced Unreal and Unity ABI fixtures. The C++ fixtures now expose UTF-8 strings, vectors and arrays alongside scalar fields.
- Added pinned TLS 1.3, chunked HTTP/1.1, HTTP/2 frame observations and fragmented or binary WebSocket messages in the IPv4 loopback JSON echo fixture. Undo restores rules for future messages.
- Studio and `voodoo top` show connected providers. Studio exposes redacted driver events and per-mod undo. `voodoo doctor` checks for driver executables and optional local development runtimes.
- The new [installers and package templates](packaging/README.md) verify release assets by SHA-256. Installers check each executable before replacing managed files and refuse to remove modified binaries.
- Browser fixes keep the Dino demo active across focus changes and reduce WebGL2 state queries in the shader demo.

These downloads require a new release. The existing `v1.0.0` tag predates the archive installers.

## v1.0.0

- Causal Trace correlates events and exports Mermaid diagrams. An HMAC and CRC32 journal lets `voodoo undo --recover` retry tracked rollbacks after an interruption. [Rollback limits](DISCLAIMER.md) still apply.
- Added `voodoo watch`, `voodoo top` and the `init`, `pack`, `verify` and `pull` package commands.
- Added scoped Windows UI Automation actions, WebGL and Canvas inspection, Unix target discovery and accessibility adapters.
- Added four [VDP v1](docs/VDP_V1_SPEC.md) drivers for Android, audio, files and clipboard, and system metrics. The [SDKs](sdk/vdp/) cover Go, TypeScript, Python, Rust and C++.
- Studio v2 added Blueprint export, Trace recording, Wish compilation and Shader Lab. MCP expanded to 24 tools.
- The [demos](scripts/demos/) cover Dino, Notepad co-op, shader effects, window portals and Studio. The [benchmark harness](benchmarks/RESULTS.md) reports medians over repeated runs.
- The CLI builds with `CGO_ENABLED=0`. Its only external Go module is [github.com/coder/websocket](go.mod).

## v0.3.0

- Added VDP v1 contract, Unified Semantic Graph, reactive schema-3 mod runtime, `diff`/`branch` time travel across globals/`localStorage`/IndexedDB/WASM, lossless WASM & Protobuf/MsgPack engines, Replay, Expose gateway, Relay rooms, DWM `layer`/`graft`, Studio (6 panels), `wish` compiler, and 18 MCP tools.
- Added showcase mods `cross-app-graft`, `live-api-bridge`, `multiverse-sandbox`, `time-sandbox`, `obsidian-live-coop`, and `canvas-companion`.

## v0.2.0

- Added isolated Chromium support, scoped CDP Fetch interception, `apply`/`heal`/`clone` workflows, `mod.toml` package loader, Sidecar daemon (`room`/`bus`/`state`/`net`), and showcase mods `cursor-party`, `discord-obsidian-fusion`, and `telemetry-shield`.

## v0.1.0

- Initial single-binary Go CLI, live CDP runtime inspector, fuse-guarded reversible ASAR patching with `.orig.bak` rollback, and 6-tool stdio MCP server.
- [Scene Director](docs/LOCAL_DEMOS.md#scene-director) connects one Notepad edit control to the Three.js r187 city. Reuse the same 60,000 points for a custom drawing, then undo on the same tab.
- [Video Shelf](docs/LOCAL_DEMOS.md#video-shelf) adds players to a local Python directory listing and restores the links on undo. The [short walkthrough](docs/media/README.md#video-shelf) shows a single page request.
