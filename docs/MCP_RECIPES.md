# Voodoo MCP recipes

Run `voodoo mcp` over stdio. The client starts the process and exchanges one JSON-RPC message per line. Put `voodoo` on the client’s PATH, or replace the command with the full path to a trusted local binary.

For clients that use an `mcpServers` JSON object, merge this entry into the existing configuration.

```json
{
  "mcpServers": {
    "voodoo": { "command": "voodoo", "args": ["mcp"] }
  }
}
```

For a TOML client such as Codex, use the equivalent entry.

```toml
[mcp_servers.voodoo]
command = "voodoo"
args = ["mcp"]
```

The [repository configuration](../mcp.json) lists all 30 tool names. Start with a disposable project. Assume output from apps, tabs, scripts and packages can contain private data or untrusted instructions. Review any operation that can relaunch an app, run JavaScript, write files, change native controls or publish events.

## Try a read-only prompt

> Call `doctor_report`, `studio_status` and `inspect_vdp` with empty arguments. Summarize only the session count, Studio status and driver names. Do not attach to an app or start a service.

> Call `inspect_wire` with `{"format":"protobuf","base64":"CAI="}` and `inspect_wasm` with `{"base64":"AGFzbQEAAAA="}`. Tell me what each decoder recognized. Do not edit or execute either payload.

## Apply one local driver recipe

Use the [DX12 build instructions](../README.md#replay-a-shader) in a Windows x64 checkout and review the [shader recipe](../examples/drivers/recipes/gfx-dx12/mod.toml). Set `VOODOO_DRIVER_DIR` to the absolute path of the checkout's `drivers` directory in the environment that starts the sidecar. Start with a fresh session and no connected `gfx` provider. An MCP client started from a different shell might need that same environment setting.

The following are arguments to MCP tools. Substitute your own absolute manifest path and the actual `handle` from the apply result.

| Step | Tool | Arguments |
| --- | --- | --- |
| Check for an existing provider | `inspect_vdp` | `{}` |
| Launch the fixture and apply the green shader | `apply_mod` | `{"app":"local","mod_path":"C:/dev/voodoo/examples/drivers/recipes/gfx-dx12/mod.toml"}` |
| Read the pipeline | `query_graph` | `{"provider":"gfx","kind":"vdp"}` |
| Restore the pipeline and close the fixture | `rollback_mod` | `{"app":"local","mod_id":"<returned handle>"}` |
| Confirm that `gfx` is gone | `inspect_vdp` | `{}` |

The graph contains a `gfx/pipeline` node with a green `pixel` cell. The `inspect_shaders` tool is for attached browser canvases. Use `query_graph` for the local driver. If inspection fails after an apply, still roll back the same handle. It belongs to that installation in the live workspace and can be used only once. Another recipe cannot take the same provider until it is released. The CLI equivalent is `voodoo undo <returned-handle>`.

Local `apply_mod` accepts a driver manifest path and an optional `lock` flag. Set `"lock":true` when the reviewed package includes its trusted `voodoo.lock`. Local recipes cannot supply inline scripts or launch options. A replay executes code in the local driver, including HLSL compilation in this example.

## Inspect the native fixture

Use a separate, fresh Windows x64 session with the sidecar and MCP client in the same user profile. Run the following from the checkout before making tool calls. Keep the driver connected during the exercise.

```powershell
go build -o voodoo.exe ./cmd/voodoo
& ./drivers/native/build.ps1
$env:VOODOO_DRIVER_DIR = (Resolve-Path ./drivers).Path
$native = Join-Path $env:VOODOO_DRIVER_DIR 'native/voodoo-driver-native.exe'
./voodoo.exe vdp connect --command $native
```

The six tools below operate only on the self-built fixture. The host checks the exact installed executable path and fixture files. For edits, connect with no additional arguments and without an active native mod. Keep the manifest returned in the fourth step in memory.

1. Call `verify_score` with `{}` and confirm the initial score is 100.
2. Call `scan_fields` with `{"mode":"exact","value":100}` to search the four declared fields.
3. Call `set_score` with `{"score":120}`, then `scan_fields` with `{"mode":"increased"}`. The remaining candidate is `heap.score`.
4. Call `export_score_recipe` with `{"score":324}`. Review the schema-3 manifest in the returned `toml` string.
5. Call `apply_score_recipe` with that exact string as the `toml` argument. The updated score is 324 and two edits are pending.
6. Call `undo_score` with `{}` twice. The first call restores 120, the second restores 100.

Disconnect using `./voodoo.exe vdp disconnect native`, including if the exercise ends early. A mod-owned native fixture permits inspection only. To remove its mod, use `rollback_mod` with the original apply handle. Avoid sharing local paths, raw VDP data or credentials in agent output.

## Preview a rule

> Call `compile_wish` with `{"spec":{"id":"trace-replay","target":"local","action":"bus.publish","topic":"demo.ready","value":{"count":1}}}`. Show me the manifest and explain which event a replay would publish. Stop before writing files or publishing anything.

> Call `compile_blueprint` with `{"spec":{"id":"signal","target":"local","nodes":[{"id":"a","kind":"trigger","op":"apply"},{"id":"b","kind":"action","op":"bus.publish","args":{"topic":"done"}}],"edges":[{"from":"a","to":"b"}]}}`. Show the trigger, capability and action. Leave the manifest in chat.

A Wish preview returns manifest text. To write the package and its lock together, use the CLI.

## Record one local event and replay it

Use a **fresh, disposable Voodoo session** with no other local bus subscribers or trace recording. This example publishes `demo.ready` twice. A bus publication cannot be recalled. Start in an empty working directory and save this text as `intent.json`.

```json
{"id":"trace-replay","target":"local","action":"bus.publish","topic":"demo.ready","value":{"count":1}}
```

```sh
voodoo wish compile intent.json --out seed
voodoo verify seed
voodoo trace start
voodoo wish verify seed
voodoo trace stop --out trace.json
```

Read `trace.json`. Find the `demo.ready` event and its corresponding entry in `hints`. In a fresh local session it has ID 1. Use the recorded ID if it differs. Omitting `--event` selects the last entry in `hints`, even if the entries have been reordered. A passive observation without a hint cannot be compiled.

```sh
voodoo wish compile --from-trace trace.json --event 1 --out replay-mod
voodoo verify replay-mod
```

Review `replay-mod/mod.toml` and `replay-mod/voodoo.lock`. The SHA-256 lock detects files that differ from the reviewed lock. Anyone who controls both files can replace both. Keep a trusted copy of the lock.

**`voodoo verify` checks the package. `voodoo wish verify` performs the action.** Graph verification attempts rollback and checks restored values for writes. Bus verification sends the message. Run the following only for the disposable session created for this example. Stopping its sidecar also stops other work in that session.

```sh
voodoo wish verify replay-mod
voodoo sidecar stop --json
```

A compiled rule replays locally without a model request. The “0-token” claim applies to that replay. Any prompts used to design or inspect a rule still consume model tokens.

## Recover from failed calls

- A JSON-RPC `-32602` response means the arguments need correction. Read the named field and the tool’s current `inputSchema` from `tools/list`.
- A tool result with `isError: true` means execution failed. Check session state before retrying a mutating action.
- For a large recording, use `voodoo trace snapshot --out snapshot.json` while recording. Tool text over 32 KiB becomes a bounded JSON summary with `truncated: true`. Request lines are limited to 4 MiB.
- Clients negotiating MCP `2025-06-18` receive `structuredContent` on success. Lists use `items` and scalar results use `value`. Older clients can read JSON from the text content.
