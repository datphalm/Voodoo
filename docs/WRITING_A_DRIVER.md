# Write a Voodoo driver in ten minutes

Build a reversible switch called **Desk light** in Go, Python or TypeScript. It lives entirely in the driver process. You can exercise the protocol without connecting to hardware, opening a browser or starting a remote service.

Run the commands from the checkout root with Go 1.27 and `voodoo` on PATH. To install the local CLI, run `go install ./cmd/voodoo`. Pick one implementation. All three use the same `demo` provider ID, so disconnect one before trying another.

## Minutes 0–2 · Connect one lamp

The host starts the driver, creates a fresh session, sends `vdp.hello` and checks its capabilities. An ordinary terminal alone cannot perform that handshake. Use absolute paths for interpreter arguments because the sidecar may be running in a different directory.

| Language | Entry point | Requirements |
| --- | --- | --- |
| Go | [demo](../examples/drivers/demo/lamp.go) | Go 1.27, standard library SDK |
| Python | [example_driver.py](../sdk/vdp/python/example_driver.py) | Python 3.10+, standard library only |
| TypeScript | [example_driver.ts](../sdk/vdp/ts/example_driver.ts) and [compiled JS](../sdk/vdp/ts/example_driver.js) | Node 24+, no runtime packages |

On macOS or Linux, run **one** of these groups.

```sh
# Go
dir=$(mktemp -d)
go build -o "$dir/lamp" ./examples/drivers/demo
voodoo vdp connect --command "$dir/lamp" -- --stdio --events

# Python
voodoo vdp connect --command "$(command -v python3)" -- -B "$PWD/sdk/vdp/python/example_driver.py" --events

# TypeScript via the checked-in JavaScript
voodoo vdp connect --command "$(command -v node)" -- "$PWD/sdk/vdp/ts/example_driver.js" --events
```

On Windows, choose one group in PowerShell 7.

```powershell
# Go
$lamp = Join-Path ([IO.Directory]::CreateTempSubdirectory().FullName) 'lamp.exe'
go build -o $lamp ./examples/drivers/demo
voodoo vdp connect --command $lamp -- --stdio --events

# Python
voodoo vdp connect --command (Get-Command python).Source -- -B (Resolve-Path sdk/vdp/python/example_driver.py).Path --events

# TypeScript via the checked-in JavaScript
voodoo vdp connect --command (Get-Command node).Source -- (Resolve-Path sdk/vdp/ts/example_driver.js).Path --events
```

The welcome should list version 1 and six capabilities. Drop `--events` to serve only query, read, write and rollback. The Go demo also implements a fixture host, so keep `--stdio` when using it as a driver.

## Minutes 2–4 · Make a reversible change

```sh
voodoo graph query 'switch[kind=vdp]'
voodoo graph read demo/lamp power
voodoo graph write demo/lamp power --value true --expected 0
voodoo graph read demo/lamp power
voodoo vdp disconnect demo
```

Look for `false` at revision 0, then `true` at revision 1. Repeating the same write before disconnect should fail because revision 0 is stale. Disconnect closes subscriptions, restores outstanding changes newest first and ends the process.

## Minutes 4–7 · Give the lamp your own behavior

Keep the local node ID `lamp`, the cell name `power` and the provider `demo` for the reference checks. Change the **display name** from `Lamp` to `Desk light` in the query handler and add a JSON attribute such as `{"room":"office"}`. Rebuild or restart the driver and run the query again. The displayed name should change while `demo/lamp` remains addressable.

- **Go** — Edit [lamp.go](../examples/drivers/demo/lamp.go). Add `"attributes": sdk.Object{"room":"office"}` to the returned node. The handler receives an `sdk.Object`. Validate the cell and the Boolean before calling `Journal.Save`. Capture the previous value in the inverse closure. Build the binary again after disconnecting.
- **Python** — Edit [example.py](../sdk/vdp/python/example.py). Add `attributes={"room": "office"}` to the node's `dict`. Use `type(value) is bool` for a Boolean switch so a numeric 1 fails validation. Run the same connect command again. No package install is required.
- **TypeScript** — Edit [example.mts](../sdk/vdp/ts/example.mts). Add `attributes: { room: "office" }` to the node object. Validate unknown inputs before narrowing them. Run `npm ci --prefix sdk/vdp/ts --ignore-scripts`, then `npm run build --prefix sdk/vdp/ts` to regenerate the JS files. The compiler and Node declarations are development dependencies. Node 24 can also run `example_driver.ts` directly while editing.

To replace the in-memory switch with an actual device, take a snapshot before a write, verify the current revision, save a reversible operation, then apply the change. Return its unique `undoId`. On rollback check for intervening edits and discard the receipt only after success. Use durable recovery for changes that must survive a driver crash. The lamp journal is intentionally in memory.

## Minutes 7–8 · Deliver events and handle failures

[Go](../examples/drivers/demo/events.go), [Python](../sdk/vdp/python/subscriptions.py) and [TypeScript](../sdk/vdp/ts/subscriptions.mts) show how to register both subscription methods, match filters, and emit a structured `lamp.power` event for a write or rollback. These examples support the lamp's switch selector, exact cells and topic prefixes. Supply your own selector matcher for a different graph.

Keep framing on one dispatch thread. Use stderr for logs. Each stdout message needs a four-byte little-endian length and at most 1 MiB of UTF-8 JSON. The SDK handles framing, raw request IDs and authentication. Never log the session token. A canceled watch sends `state.unsubscribe`. Stop that stream **before** acknowledging it. A canceled mutation can close the entire connection, so restore on EOF as well as `vdp.close`.

Return `-32601` for unsupported methods, `-32602` for invalid arguments or stale receipts, and `-32000` for provider failures. The handshake reserves `-32001` for authorization failures. See the [wire specification](VDP_V1_SPEC.md) for the full envelopes, limits and lifecycle.

## Minutes 8–10 · Prove it works

```sh
go test -count=1 -v -run '^TestReferenceDrivers$' ./sdk/vdp/conformance
go test -race -count=1 ./sdk/vdp/go/... ./examples/drivers/demo
python3 -B -E -S -m unittest discover -s sdk/vdp/python
node --test sdk/vdp/ts/vdp.test.mjs
```

Use `python` on Windows. To run just one implementation, use `-run '^TestReferenceDrivers$/^Python$'` or substitute `Go` or `TypeScript`. Set `VOODOO_SDK_REQUIRED=1` to fail on missing tools. Race builds require a supported C compiler.

The [reference suite](../sdk/vdp/conformance/reference_test.go) has **116 leaf cases per driver**. It reuses 18 common driver checks and adds 12 handshakes, 12 envelope checks, 12 ID cases, 24 argument checks, 16 filters, 16 subscription checks and 6 lifecycle cases. Parent groups are excluded. The original five-language suite remains available via `go test -count=1 ./sdk/vdp/conformance`.

For a new executable, add a local `*_test.go` in `sdk/vdp/conformance` with the following test and point it at your binary. Use `[]string{"python3", "/absolute/path/driver.py"}` for a script. These checks exercise transport and session behavior with the VDP v1 handshake.

```go
package conformance

import "testing"

func TestMyDriver(t *testing.T) {
    cmd := []string{"/absolute/path/to/my-driver"}
    checkHandshake(t, cmd)
    checkEnvelope(t, cmd)
    checkBounds(t, cmd)
}
```

Run `go test -count=1 -run '^TestMyDriver$' ./sdk/vdp/conformance`. Add assertions for your own node IDs, actions, rollback order and cancellation. The lamp-specific tests expect a particular device and receipt sequence, so keep a compatibility fixture if you change the graph.
