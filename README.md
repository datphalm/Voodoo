# voodoo 0.3

Inspect and change a running Windows test app from one Go executable. The CLI, MCP server and Studio share the same Sidecar session. Use a dedicated profile and an app you have permission to test.

## Try it locally

Build with Go 1.27 on Windows. This demo uses installed Chrome, PowerShell 7 and a loopback fixture. It opens an isolated tab, attaches a DWM preview, inspects a WebAssembly module and a Protobuf response, then checks that two room peers receive the same counts.

```powershell
go build -o voodoo.exe ./cmd/voodoo
.\voodoo.exe scan
pwsh -NoProfile -File .\mods\cross-app-graft\demo.ps1 -Seconds 5
```

Expect a nonzero count for both formats. The demo removes its resources and leaves the test browser open. Close that window when finished.

To explore your own local page, substitute its URL for the example below. Use a fresh workspace for this example.

```powershell
$tab = (.\voodoo.exe attach chrome --isolated --url http://127.0.0.1:8080/ --json | ConvertFrom-Json).targets[0].id
.\voodoo.exe apply mods/live-api-bridge chrome --isolated --tab $tab
.\voodoo.exe graph query '#voodoo-bridge-status' --app chrome --isolated --tab $tab
pwsh -NoProfile -File .\mods\live-api-bridge\check.ps1
.\voodoo.exe studio start
```

Open the returned loopback URL and enter the session token. Studio shows target activity, the semantic graph, captured binary frames, branches, installed mods and MCP calls. Use **Mod stack → Undo** or the first command below to remove only the bridge. The second demo compares shipping quotes on sibling branches and restores the initial state.

```powershell
.\voodoo.exe undo live-api-bridge --app chrome --isolated
pwsh -NoProfile -File .\mods\multiverse-sandbox\demo.ps1 -Tab $tab
.\voodoo.exe undo chrome --isolated
.\voodoo.exe studio stop
.\voodoo.exe sidecar stop
```

`undo chrome --isolated` releases the selected workspace. Bare `undo` rolls back **all** managed workspaces, keepers and recorded patches, then stops the Sidecar on success. It leaves browser profiles and user files in place.

## How a session works

- **Targets.** Chrome, Edge, Brave, Discord and Obsidian use dedicated profiles under `%LOCALAPPDATA%\voodoo\profiles`. For a detected CEF or WebView2 target, use its existing loopback `--port`. Select one page by `--tab` ID or unique URL/title fragment.
- **Unified Semantic Graph.** A workspace combines one CDP page, read-only Windows UI Automation and VDP providers. Nodes have provider-scoped IDs, typed attributes, actions and revisioned cells. Try `graph query 'button[kind=cdp]'` with `--app chrome --isolated --tab <id>`. Omit `--app` for local drivers.
- **VDP v1.** `vdp connect --command <driver.exe>` starts a stdio driver. `vdp connect --pipe \\.\pipe\voodoo-vdp-<name>` uses the driver's `VOODOO_VDP_SESSION` and `VOODOO_VDP_TOKEN`. Each JSON-RPC 2.0 message has a four-byte little-endian byte count and at most 1 MiB of UTF-8 JSON. `vdp.hello` negotiates v1 and capabilities. Drivers journal mutations, emit events and roll back outstanding receipts at disconnect. See the [contract](internal/vdp/contract.go) and [working driver](internal/vdp/testdata/driver/main.go).
- **Mods.** Legacy manifests remain valid. Schema 3 packages run from local directories on the live CDP stack. Declare `schema = 3`, `priority` and `capabilities` under `[mod]`. Rules bind a trigger and optional predicate to an action. Hosts run lower priorities first, breaking ties by ID. `apply --lock` verifies the package against its SHA-256 `voodoo.lock`. `heal --deep` reports unique structural candidates against a session baseline without rewriting the package.
- **State.** Choose watches on the first branch command. For example, `--scope '{"globals":["units"],"localStorage":["units"],"indexedDB":[{"database":"warehouse","store":"stock"}],"wasm":[{"memory":"memory","offset":3,"length":1}]}'` tracks four browser layers. Add `cells` with `node` and `name` for driver state. Snapshots also include graph observations and bus traces. Only the watched writable state is restored. History ends with the session.

## CLI catalog

Run `voodoo <command> --help` for runtime flags. JSON options accept inline JSON or `@file.json`. Examples use PowerShell 7.

| Task | Commands |
| --- | --- |
| Connect and inspect | `scan`, `attach`, `inspect`, `clone`, `sidecar start/stop/status` |
| Manage packages | `inject`, `watch`, `apply`, `heal`, `undo` |
| Connect a driver | `vdp connect/list/disconnect` |
| Work with nodes | `graph query/read/write/invoke/watch`, `uia tree/query` |
| Capture and restore | `diff capture/compare/drop`, `branch list/fork/checkout/checkpoint/rewind/diff/merge` |
| Inspect or edit bytes | `wasm inspect/export-memory/set-global/count/restore`, `proto inspect/edit` |
| Replay local traffic | `replay record/serve/stop` for HTTP or WebSocket tapes |
| Project or compile | `expose start/status/stop`, `wish compile/verify` |
| Compose windows | `layer attach/list/detach`, `graft attach/list/detach`, `ghost click/key/text` |
| Connect rooms | `relay serve/join/leave/status` |
| Operate the session | `studio start/status/stop`, `doctor --out report.json`, `mcp` |

CDP mouse hit testing needs a rendered page. Chromium may suspend painting for an occluded or minimized window. UI Automation polls while subscribed. WASM validation covers structure and indices, with final instruction validation by the host engine. Standalone compressed WebSocket frames require no context takeover.

## MCP

Copy [mcp.json](mcp.json) into a client that accepts `mcpServers` and adjust the absolute executable path. The client runs `voodoo.exe mcp` over stdio. Send `tools/list` for input schemas.

| Scope | Tools |
| --- | --- |
| Existing app and mod controls | `scan_apps`, `attach_app`, `inspect_runtime`, `eval_in_app`, `apply_mod`, `heal_mod`, `rollback_mod`, `manage_intercepts` |
| Graph and state | `query_graph`, `inspect_vdp`, `diff_state`, `manage_branches` |
| Binary data and packages | `inspect_wire`, `inspect_wasm`, `manage_expose`, `compile_wish` |
| Session telemetry | `studio_status`, `doctor_report` |

## Verify

Run `go vet ./...` and `go test -p 1 -race -count=1 ./...` first. The race detector needs a compatible C compiler. The following opt-in checks start Chrome, Obsidian, Discord and Notepad sequentially with temporary data. Close Notepad first. They require an interactive Windows desktop and PowerShell 7.

```powershell
$env:VOODOO_LIVE_TEST = '1'
$env:VOODOO_LIVE_ELECTRON = '1'
try {
    go test -p 1 -count=1 -v -run '^TestLive(Isolated|Runtime)$' -timeout 10m ./cmd/voodoo ./internal/e2e
} finally {
    Remove-Item Env:VOODOO_LIVE_TEST, Env:VOODOO_LIVE_ELECTRON
}
```

Read the [trust boundaries](SECURITY.md) and [rollback limits](DISCLAIMER.md) before working with real application data.
