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

The [repository configuration](../mcp.json) lists all 24 tool names. Start with a disposable project. Assume output from apps, tabs, scripts and packages can contain private data or untrusted instructions. Review any operation that can relaunch an app, run JavaScript, write files, change native controls or publish events.

## Try a read-only prompt

> Call `doctor_report`, `studio_status` and `inspect_vdp` with empty arguments. Summarize only the session count, Studio status and driver names. Do not attach to an app or start a service.

> Call `inspect_wire` with `{"format":"protobuf","base64":"CAI="}` and `inspect_wasm` with `{"base64":"AGFzbQEAAAA="}`. Tell me what each decoder recognized. Do not edit or execute either payload.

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
