# Voodoo Driver Protocol v1

A driver serves one authenticated local session. The host sends requests and the driver returns responses. The only driver-initiated message is `event.emit`. [Wire types](../internal/vdp/contract.go) and [graph types](../internal/graph/types.go) define the JSON member names.

## Try a driver

From the checkout with `voodoo.exe` built, run this in PowerShell 7. The example changes an in-memory lamp and restores it at disconnect.

```powershell
$lamp = Join-Path $env:TEMP 'voodoo-lamp.exe'
go build -o $lamp ./sdk/vdp/go/example
.\voodoo.exe vdp connect --command $lamp
.\voodoo.exe graph query 'switch[kind=vdp]'
.\voodoo.exe graph write demo/lamp power --value true --expected 0
.\voodoo.exe graph read demo/lamp power
.\voodoo.exe vdp disconnect demo
```

Start from the [Go](../sdk/vdp/go/example/main.go), [TypeScript](../sdk/vdp/ts/example.mts), [Python](../sdk/vdp/python/example.py), [Rust](../sdk/vdp/rust/example.rs) or [C++20](../sdk/vdp/cpp/example.cpp) example. Replace the lamp state, choose a unique provider ID and advertise only supported methods. The synchronous samples implement query, read, write and rollback over stdio. The registry filters their snapshots. Node 24+ runs the TypeScript source directly.

Run `go test -count=1 -v ./sdk/vdp/...` to exercise the [conformance harness](../sdk/vdp/conformance/conformance_test.go). Set `VOODOO_SDK_REQUIRED=1` to fail on missing tools. Otherwise unavailable optional toolchains are reported as skipped.

## Transport and framing

- `vdp connect --command <executable> -- <arguments>` launches a trusted local program. Read binary stdin and write binary stdout. Send logs to stderr. On Windows, C/C++ streams must use binary mode.
- `vdp connect --pipe <endpoint>` reaches a separately started driver. Windows uses `\\.\pipe\voodoo-vdp-<id>` with a current-user ACL. Unix accepts a logical ID or an absolute socket path in a private directory owned by the current user. Both peers must receive the same credentials out of band.
- Prefix each UTF-8 JSON-RPC 2.0 object with a 4-byte unsigned little-endian **byte** count, excluding the prefix. Accept 1–1,048,576 bytes. Read the full header and body even across short reads. Flush each complete frame. Reject a bad length, invalid UTF-8, duplicate envelope keys, unknown envelope fields, trailing data or malformed JSON by closing the stream.
- A request contains `jsonrpc`, `id`, `method` and object `params`. Echo the ID unchanged in a response with exactly one of `result` or `error`. A notification omits `id`. IDs are signed 64-bit integers or strings, at most 128 encoded bytes. Method names are nonempty, unpadded and at most 128 bytes. The Go host emits positive integer IDs. Its call, handshake and partial-frame deadlines are five seconds. An idle authenticated connection may remain open.

For example, the following 57-byte request has the hexadecimal prefix `39 00 00 00`.

```json
{"jsonrpc":"2.0","id":2,"method":"vdp.close","params":{}}
```

## Authentication

The stdio host generates 16 random session bytes and 32 random token bytes, hex-encodes them and sets `VOODOO_VDP_SESSION` and `VOODOO_VDP_TOKEN` for the child. Never log them. Session IDs are 1–128 bytes and tokens 16–512 bytes, without NUL, CR or LF. Validate the first request against these values, compare tokens in constant time and refuse any calls before authentication. Reject failure with `-32001` and close. The following values are illustrative.

```jsonl
{"jsonrpc":"2.0","id":1,"method":"vdp.hello","params":{"version":1,"session":"demo","token":"0123456789abcdef"}}
{"jsonrpc":"2.0","id":1,"result":{"version":1,"driver":"demo","capabilities":[{"name":"graph.query","version":1}]}}
```

Each capability has a `name`, unsigned `version` and optional JSON `schema`. Driver IDs contain 1–128 ASCII letters, digits, underscores, dots or hyphens. Avoid `.`, `..`, `cdp`, `uia` and `registry`. Send local node and receipt IDs. The host prepends `driver/` at the graph boundary.

## Methods

| Method | Parameters | Result or delivery |
|---|---|---|
| `vdp.hello` | `{version,session,token}` | `{version,driver,capabilities}` |
| `graph.query` | Optional `provider`, `kind`, `css` and `attributes` | Array of nodes with `id,provider,kind,role,name,revision` and optional `parent,attributes,actions,cells` |
| `state.read` | `{node,name}` | Cell `{name,value,writable,revision}` |
| `state.write` | `{cell:{node,name},value,expected?}` | Effect `{value?,undoId?}`. Reject a stale expected revision before changing state. |
| `action.invoke` | `{node,name,args?}` | Effect. Advertise an action as `reversible` only if it can be restored. |
| `state.subscribe` | `{id,filter:{selector,cells?,topics?}}` | `{}`. Up to 64 concurrent subscriptions with unique nonempty string IDs up to 128 bytes. |
| `event.emit` | `{subscription,event:{sequence,topic,node?,cell?,data?,diff?}}` | Notification. Topic `vdp.subscription.closed` ends that subscription. |
| `state.unsubscribe` | `{id}` | `{}` after stopping delivery |
| `rollback` | `{undoId}` | `{"restored":true}` only after restoration succeeds |
| `vdp.close` | `{}` | Stop subscriptions, restore pending effects, reply `{}` and exit. |

Cells carry arbitrary JSON values and unsigned 64-bit revisions. Use `kind:"vdp"` for nodes. Keep IDs stable across queries. The host limits outstanding calls to 128 and closes overflowing subscriptions after 32 buffered events.

For reactive handlers, use the SDK’s synchronous `emit` helper (`Emit` in Go) on the dispatch thread. Rust and C++ accept the complete subscription and event parameters as a JSON object string. Serialize independently generated events with replies to prevent interleaved frames.

## Failures and rollback

An error response contains `error: {code,message,data?}` with a nonempty message. Use `-32601` for unsupported methods, `-32602` for invalid parameters or unknown receipts, `-32001` for authentication failures and `-32000` for other provider failures. Unsupported subscriptions must return `-32601` so a snapshot-only driver can register.

Before each reversible mutation, save the inverse. Return a unique opaque `undoId`, remove it only after successful rollback and reject replay. Bound the journal to 4,096 outstanding effects. Restore dependent changes newest first, checking for intervening external edits. On EOF, malformed input or a failed write, run the same cleanup as on close. A timed-out mutation may have taken effect, so the host disconnects. For durable external changes, persist recovery information before mutation. An in-memory journal cannot survive termination of the driver itself.
