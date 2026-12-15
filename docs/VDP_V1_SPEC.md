# Voodoo Driver Protocol v1

A driver serves one authenticated local session. The host sends requests and the driver returns responses. The only driver-initiated message is `event.emit`. [Wire types](../internal/vdp/contract.go) and [graph types](../internal/graph/types.go) define the JSON member names.

## Try a driver

The [ten-minute guide](WRITING_A_DRIVER.md) covers the three runnable reference drivers, optional event delivery, and per-driver conformance tests.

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
- Prefix each UTF-8 JSON-RPC 2.0 object with a 4-byte unsigned little-endian **byte** count, excluding the prefix. Accept 1–1,048,576 bytes. Read the full header and body even across short reads. Flush each complete frame. Close the stream on a bad length, invalid UTF-8, an unpaired Unicode surrogate, duplicate keys anywhere in the object, unknown envelope fields, trailing data or malformed JSON. EOF between frames is a normal disconnect. EOF within a header or payload means the frame was truncated.
- A request contains `jsonrpc`, `id`, `method` and object `params`. Use `{}` when no arguments are needed. Member names are case-sensitive. Echo the ID unchanged in a response with exactly one of `result` or `error`. A notification omits `id`. IDs are signed 64-bit integers or strings, at most 128 encoded bytes. Method names are nonempty, unpadded and at most 128 bytes. The Go host emits positive integer IDs. Its call, handshake and partial-frame deadlines are five seconds. An idle authenticated connection may remain open. VDP v1 has no periodic ping requirement.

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

Each capability has a unique method `name`, positive unsigned `version` and optional JSON `schema`. Advertise both `state.subscribe` and `state.unsubscribe` when supporting subscriptions. Driver IDs contain 1–128 ASCII letters, digits, underscores, dots or hyphens. Avoid `.`, `..`, `cdp`, `uia` and `registry`. Send local node and receipt IDs. The host prepends `driver/` at the graph boundary.

## Methods

| Method | Parameters | Result or delivery |
|---|---|---|
| `vdp.hello` | `{version,session,token}` | `{version,driver,capabilities}` |
| `graph.query` | Optional `provider`, `kind`, `css` and `attributes` | Array of nodes with `id,provider,kind,role,name,revision` and optional `parent,attributes,actions,cells` |
| `state.read` | `{node,name}` | Cell `{name,value,writable,revision}` |
| `state.write` | `{cell:{node,name},value,expected?}` | Effect `{value?,undoId?}`. If present, `expected` must be an unsigned 64-bit integer. Reject null or a stale revision before changing state. |
| `action.invoke` | `{node,name,args?}` | Effect. Advertise an action as `reversible` only if it can be restored. |
| `state.subscribe` | `{id,filter:{selector,cells?,topics?}}` | `{}`. Up to 64 concurrent subscriptions with unique nonempty string IDs up to 128 bytes. |
| `event.emit` | `{subscription,event:{sequence,topic,node?,cell?,data?,diff?}}` | Notification. Topic `vdp.subscription.closed` ends that subscription. |
| `state.unsubscribe` | `{id}` | `{}` after stopping delivery |
| `rollback` | `{undoId}` | `{"restored":true}` only after restoration succeeds |
| `vdp.close` | `{}` | Stop subscriptions, restore pending effects, reply `{}` and exit. |

Cells carry arbitrary JSON values and unsigned 64-bit revisions. Use `kind:"vdp"` for nodes. Keep IDs stable across queries. The host limits outstanding calls to 128 and closes overflowing subscriptions after 32 buffered events.

For reactive handlers, use the SDK’s synchronous `emit` helper (`Emit` in Go) on the dispatch thread. Rust and C++ accept the complete subscription and event parameters as a JSON object string. Serialize independently generated events with replies to prevent interleaved frames.

## Failures and rollback

An error response contains `error: {code,message,data?}` with an integer code and a nonempty message. Use `-32601` for unsupported methods, `-32602` for invalid parameters or unknown receipts, `-32001` for authentication failures and `-32000` for other provider failures. Unsupported subscriptions must return `-32601` so a snapshot-only driver can register. A valid envelope with invalid arguments can be retried on the same connection. For example, a nonempty `vdp.close` parameter object returns `-32602` and leaves the session open.

Before each reversible mutation, save the inverse. Return a unique opaque `undoId`, remove it only after successful rollback and reject replay. Bound the journal to 4,096 outstanding effects. Restore dependent changes newest first, checking for intervening external edits. On EOF, malformed input or a failed write, run the same cleanup as on close. A timed-out mutation may have taken effect, so the host disconnects. For durable external changes, persist recovery information before mutation. An in-memory journal cannot survive termination of the driver itself.

## Built-in drivers

The CLI and eight driver executables build for Windows x64, Linux x64, macOS x64 and macOS arm64. Each driver requires its own platform APIs and runtime files. Check the [release layout](../packaging/README.md) and `voodoo doctor --json` before trying a live session.

### System drivers

- [Android](../cmd/voodoo-driver-android/main.go) uses a local ADB server. Discovery alone advertises only `graph.query`. Selecting a device and package enables reads. Reversible input needs explicit authorization.
- [Audio](../cmd/voodoo-driver-audio/main.go) uses Windows WASAPI. An empty session list is valid. Writes require an explicit PID and permission, and shared sessions remain read-only.
- [Files and clipboard](../cmd/voodoo-driver-fsclip/main.go) watches an existing file, a flat directory or Windows clipboard text. Text writes need explicit permission. New durable file receipts check the identity, contents and permission bits of the edited file and its backup before restoration.
- [System monitor](../cmd/voodoo-driver-sysmon/main.go) exposes read-only Windows process and TCP statistics for one PID.

All four drivers attempt orderly shutdown on EOF, interrupt and, on Unix, SIGTERM. The Go host gives a subprocess two seconds to exit after transport loss. After a write or action request it allows up to twelve seconds so a running call and rollback each have their five-second budget. A forced termination can interrupt cleanup. Drivers launched through the host’s journaled command path persist recovery claims for external changes. A separately started pipe driver must arrange its own durable recovery.

### Local fixture drivers

These drivers use the same VDP v1 methods as the SDKs. Action names belong to individual nodes and are discovered by `graph.query`. The Windows x64 examples require the self-built companions in each driver's `testdata/fixture` directory. See [setup and replay](../README.md). All node IDs in the wire examples are local to a driver. The CLI adds the provider name, for example `gfx/pipeline`.

| Driver | Local node | Scope |
| --- | --- | --- |
| [native](../drivers/native/README.md) | `fixture` | The self-built native child exposes a bounded score recipe and four declared fields for comparison. |
| [gfx](../drivers/gfx/README.md) | `pipeline` | Select `dx11` (default), `dx12`, `opengl` or `vulkan` at process startup. Read `pixel` and `stats`, write `wireframe` or invoke `shader.push`. |
| [vm](../drivers/vm/README.md) | `root`, `player` | Select `jvm` (default), `python`, `dotnet`, `unreal` or `unity`. The last two are reduced ABI layouts. |
| [net](../drivers/net/README.md) | `loopback` | A private TLS echo service binds to `127.0.0.1:0`. No host, port, certificate pin or raw socket is supplied through VDP. |

Run the following examples on **separate authenticated connections**, one per driver. Each line is a JSON-RPC body to frame individually. Read each result before continuing. For each reversible action, retain its returned `result.undoId`. To undo, replace `RECEIPT` with the actual opaque string. Close the session with `vdp.close` when done.

#### DirectX 12

Start `voodoo-driver-gfx.exe -backend dx12`. The WARP renderer reads an interior pixel from the offscreen texture. The following sequence changes opaque red to green, then draws the edges of the triangles on an opaque black background.

```jsonl
{"jsonrpc":"2.0","id":2,"method":"state.read","params":{"node":"pipeline","name":"pixel"}}
{"jsonrpc":"2.0","id":3,"method":"action.invoke","params":{"node":"pipeline","name":"shader.push","args":{"source":"float4 main() : SV_Target { return float4(0,1,0,1); }"}}}
{"jsonrpc":"2.0","id":4,"method":"state.read","params":{"node":"pipeline","name":"pixel"}}
{"jsonrpc":"2.0","id":5,"method":"state.write","params":{"cell":{"node":"pipeline","name":"wireframe"},"value":true}}
{"jsonrpc":"2.0","id":6,"method":"state.read","params":{"node":"pipeline","name":"stats"}}
{"jsonrpc":"2.0","id":7,"method":"rollback","params":{"undoId":"RECEIPT"}}
{"jsonrpc":"2.0","id":8,"method":"rollback","params":{"undoId":"RECEIPT"}}
{"jsonrpc":"2.0","id":9,"method":"state.read","params":{"node":"pipeline","name":"pixel"}}
```

Use the receipt from 5 for request 7, then the receipt from 3 for request 8. The final pixel is `[255,0,0,255]`. DX12 fences completed draws before releasing resources. Invalid HLSL leaves the active pipeline and receipt stack intact. Only apply self-contained shader code you trust.

#### VM field watches and transactions

Start `voodoo-driver-vm.exe -backend jvm`. Subscribe to changes in the player's score and update two fields together. Notifications may precede the corresponding response. Route them by subscription ID and match responses by request ID.

```jsonl
{"jsonrpc":"2.0","id":2,"method":"state.subscribe","params":{"id":"scores","filter":{"selector":{},"topics":["vm.watch"],"cells":[{"node":"player","name":"score"}]}}}
{"jsonrpc":"2.0","id":3,"method":"action.invoke","params":{"node":"root","name":"batch","args":{"writes":[{"path":"/root/level","value":8},{"path":"/root/player/score","value":205}]}}}
{"jsonrpc":"2.0","id":4,"method":"state.read","params":{"node":"player","name":"score"}}
{"jsonrpc":"2.0","id":5,"method":"rollback","params":{"undoId":"RECEIPT"}}
{"jsonrpc":"2.0","id":6,"method":"state.unsubscribe","params":{"id":"scores"}}
```

One receipt covers 1–32 distinct writable paths. A bad suffix rejects the entire batch. The fixture commits the command atomically relative to its own command stream. Rollback compares the expected values before restoring both fields. This subscription sees two `vm.watch` events, one for the score change and one for its undo. Each includes the cell, sequence and `data` with `changed`, `undo` and `revision`. Read the cell for the value. Watches cover changes through this adapter, including recipes. There is no background scan of other processes.

#### Network rule lifetime

Start `voodoo-driver-net.exe`. Apply one rule to an HTTP/2 POST and a fragmented binary WebSocket message. Undo the rule and send the original POST again.

```jsonl
{"jsonrpc":"2.0","id":2,"method":"action.invoke","params":{"node":"loopback","name":"rule.add","args":{"scope":"both","field":"message","from":"hello","to":"green"}}}
{"jsonrpc":"2.0","id":3,"method":"action.invoke","params":{"node":"loopback","name":"exchange","args":{"backend":"go","protocol":"h2","body":"{\"message\":\"hello\"}"}}}
{"jsonrpc":"2.0","id":4,"method":"action.invoke","params":{"node":"loopback","name":"exchange","args":{"backend":"openssl","protocol":"ws-binary-fragmented","body":"{\"message\":\"hello\"}"}}}
{"jsonrpc":"2.0","id":5,"method":"rollback","params":{"undoId":"RECEIPT"}}
{"jsonrpc":"2.0","id":6,"method":"action.invoke","params":{"node":"loopback","name":"exchange","args":{"backend":"go","protocol":"h2","body":"{\"message\":\"hello\"}"}}}
```

The first two echoes contain `green`. The last contains `hello` on a later stream. Each client checks the in-memory server leaf's SHA-256 digest before sending application bytes. Schannel uses TLS 1.2 and OpenSSL uses TLS 1.3. Both support `http`, `chunked`, `ws`, `ws-fragmented`, `ws-binary` and `ws-binary-fragmented`. Binary frames carry UTF-8 JSON objects. The Go client opens a fifth connection on demand with TLS 1.3 and ALPN `h2`. It serializes POSTs and checks HEADERS and DATA frames against the echo. Each input and transformed object is limited to 8,192 bytes. The four-client `batch` action remains HTTP/1.1 and WebSocket only. A rollback changes future traffic. Delivered messages cannot be recalled.

### Host events and undo handles

The sidecar reserves `native.rollback`, `gfx.swap`, `vm.mutate`, `vm.watch` and `net.trace` for matching registry providers. Authenticated bus subscribers receive a sequence in `data`. Opt in with `/ws/bus?driverEvents=1` to include the driver and event name. For example, a projected update can contain `{"sequence":2,"driver":"vm","event":"vm.watch"}`. These summaries omit raw node IDs, cell names, values and credentials. Direct VDP results can include private payloads, so do not publish them as diagnostics.

When `voodoo apply <mod.toml> local --json` succeeds, the host owns the connection and the driver receipt. Use the returned `handle` with `voodoo undo <handle>` or [MCP rollback](MCP_RECIPES.md). The host checks the local manifest, pins the driver and selected companion files and journals process ownership. Successful undo restores the edit and disconnects the driver. A terminated renderer's COM objects and a terminated VM's objects cannot be reconstructed from the process journal.

## Launch a separately built target

The launch tests cover the cooperative programs in [examples/drivers/targets](../examples/drivers/targets/). Build them in a new local directory on Windows x64 with UCRT64, JDK 17, Vulkan development files and `glslc`. Review the source before compiling. The following example uses the JVM adapter.

```powershell
go build -o voodoo.exe ./cmd/voodoo
& ./drivers/vm/build.ps1 -Backend jvm
$out = Join-Path $env:TEMP ("voodoo-targets-" + [guid]::NewGuid())
& ./examples/drivers/targets/build.ps1 -OutDir $out
$counter = Join-Path $out 'Counter.class'
$digest = (Get-FileHash -Algorithm SHA256 -LiteralPath $counter).Hash.ToLowerInvariant()
$vm = (Resolve-Path ./drivers/vm/voodoo-driver-vm.exe).Path
./voodoo.exe vdp connect --command $vm -- -backend jvm -launch $counter -allow-sha256 $digest
if ($LASTEXITCODE) { throw 'Could not connect the VM driver' }
try {
    ./voodoo.exe graph read vm/player score --json
} finally {
    ./voodoo.exe vdp disconnect vm
}
```

Expect 107 from the Counter sample. A successful handshake alone does not establish launch approval. The first authenticated observation checks the absolute path and digest before launch. The file remains pinned until close. A digest verifies byte identity only. The program runs with your user's permissions.

| Reviewed file | Compatible launch mode |
| --- | --- |
| `Counter.class`, `counter.py` | JVM or CPython Counter program, respectively |
| `host.exe` | Native score extension, DX11 WARP extension or Schannel loopback clients |
| `preview.exe` | Vulkan preview with the fixture layer |

Launch flags stay outside saved recipes. DirectX 12, OpenGL, CoreCLR and both engine ABI harnesses use the bundled children only.
