# Changelog

## Unreleased

- The release workflow builds the CLI and four drivers for Windows x64, Linux x64 and both Intel and Apple silicon Macs. It keeps the individual executable downloads and adds a ZIP or tar archive per platform.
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
