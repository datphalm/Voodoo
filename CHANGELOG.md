# Changelog

## v1.0.0

- **Core observability & resilience**: Added Causal Trace correlation and Mermaid export (`internal/trace`), HMAC/CRC32 write-ahead journal with crash-safe `voodoo undo --recover` (`internal/journal`), target-generation `watch` supervisor (`internal/watch`), `voodoo top` TUI dashboard (`internal/tui`), and locked package lifecycle `init`/`pack`/`verify`/`pull` (`internal/pkgmgr`).
- **Accessibility, shaders & cross-OS**: Added scoped Win32 UIA pattern execution with receipt-backed rollback (`internal/uia`), live WebGL/2D canvas shader inspection and reversible pass stacking (`internal/shader`), and Unix target discovery plus AT-SPI/AX/D-Bus wire bridges (`internal/platform`).
- **VDP v1 ecosystem**: Shipped four standalone drivers (`voodoo-driver-android`, `voodoo-driver-audio`, `voodoo-driver-fsclip`, `voodoo-driver-sysmon`), five zero-dependency SDKs (`sdk/vdp/{go,ts,python,rust,cpp}`), conformance suite, and [`docs/VDP_V1_SPEC.md`](docs/VDP_V1_SPEC.md).
- **Studio v2 & MCP**: Expanded Studio to 9 panels adding Blueprint visual node-graph export, Trace recording/Wish compilation, and Shader Lab; extended MCP to 24 tools while preserving the exact `v0.3.0` schema hash for tools 1–18.
- **Hero showcase mods & demos**: Added `dino-multiverse`, `notepad-multiplayer`, `canvas-xray-shader`, and `window-portal` with five Windows PowerShell 5.1 / `pwsh` demo launchers in `scripts/demos/` (including `demo-studio-wish.ps1`).
- **Verification & performance**: Completed 12-target parser fuzzing, 60s soak testing, full `-race` verification across all packages, hot-path zero-alloc optimization, 3-run median benchmark harness (`benchmarks/RESULTS.md`), and live Windows E2E with GDI/USER/handle/goroutine and COM ref-count checks.
- **Zero new dependencies**: Kept `go.mod` and `go.sum` byte-identical (`github.com/coder/websocket` remains the sole external dependency).

## v0.3.0

- Added VDP v1 contract, Unified Semantic Graph, reactive schema-3 mod runtime, `diff`/`branch` time travel across globals/`localStorage`/IndexedDB/WASM, lossless WASM & Protobuf/MsgPack engines, Replay, Expose gateway, Relay rooms, DWM `layer`/`graft`, Studio (6 panels), `wish` compiler, and 18 MCP tools.
- Added showcase mods `cross-app-graft`, `live-api-bridge`, `multiverse-sandbox`, `time-sandbox`, `obsidian-live-coop`, and `canvas-companion`.

## v0.2.0

- Added isolated Chromium support, scoped CDP Fetch interception, `apply`/`heal`/`clone` workflows, `mod.toml` package loader, Sidecar daemon (`room`/`bus`/`state`/`net`), and showcase mods `cursor-party`, `discord-obsidian-fusion`, and `telemetry-shield`.

## v0.1.0

- Initial single-binary Go CLI, live CDP runtime inspector, fuse-guarded reversible ASAR patching with `.orig.bak` rollback, and 6-tool stdio MCP server.
