# Native VDP v1 fixture driver

From the checkout root on Windows x64 with Go 1.27 and MSYS2 UCRT64 installed, run

```powershell
& ./drivers/native/build.ps1
go run -mod=readonly ./examples/drivers/demo native
go test -mod=readonly -count=1 -v ./drivers/native
```

Keep `voodoo-driver-native.exe` beside its `testdata/fixture/native-fixture.exe` tree. The Go driver starts this single child on demand after VDP authentication. The child has no address, bytecode, process or window selection API. It uses inherited private pipes. The shared Go session and process helpers live under [drivers/internal/driverkit](../internal/driverkit).

The local node is `fixture`, scoped to `native/fixture` in the host registry. Use `state.write` with the revision returned by `state.read`. Keep undo receipts in reverse order. Explicit rollback and disconnect restore pending properties.

| Writable property | Accepted values | Readback |
| --- | --- | --- |
| patch | 0 or 1 | value 7 or 42, guarded, walRecords |
| scale | 0.25 through 4 | time reports virtualMs, realMs, tickMs, samples |
| paused | boolean | time continues measuring real time |
| score | signed int32 | score, address |

| Action | JSON args | Effect |
| --- | --- | --- |
| fault | `{"kind":"illegal"}` or `{"kind":"access"}` | The fixed test leaf faults once, restores its active preimage and emits native.rollback to matching subscribers. |
| input | `{"event":"keydown"}`, keyup, click or reset | The hidden message window tracks A, clicks and cursor samples. |
| step | `{"ms":37}` | Advance a paused clock by 1 through 3,600,000 ms. |
| sleep | `{"ms":80}` | Wait 1 through 1,000 virtual ms while running. |
| scan | `{"mode":"exact","value":100}`, then `{"mode":"unchanged"}` | Exact restarts a search over four declared heap and static fields. Changed, unchanged, increased and decreased refine the previous result. |
| scan.verify | `{}` | Resolve the unique heap score anchor and check it against the live pointer chain. The Wave 1 alias `signature` is still accepted over VDP. Only `scan.verify` is advertised because MCP redacts the alias as a possible secret. |
| recipe.export | `{"score":325}` | Return a deterministic schema-3 mod.toml string. |
| recipe.apply | `{"toml":"..."}` or the manifest's pattern and score | Recheck the signature and return a score receipt. |

Input deliveries and elapsed time cannot be undone. The timer wrappers affect only this fixture. Closing it destroys the window and sampling thread. The exception handler accepts only the two known fault sites on the owner thread. The command thread is the sole caller of the aligned leaf. Flushed preimages for the leaf and score are private delete-on-close files. The associated memory ceases to exist when the child exits. The recipe contains no PID, address or network dependency. Host driver approval and path resolution still apply when installing a manifest outside the demo.

## External score extension

The separately compiled [extension host](../../examples/drivers/targets/host.cpp) can lend its own signed integer to `voodoo-native-rt.dll`. Pass `-launch <absolute-host.exe> -allow-sha256 <reviewed-host-digest>` to the driver when connecting. The host and extension stay pinned while the child runs. The host loads the extension by its absolute path and calls its exported `run` entry point over inherited pipes. The graph exposes only `pid`, `handles` and writable `score` in this mode. The host checks that its original score has been restored on exit, including when the pipe closes with an outstanding change. The ordinary fixture retains the scanner, clock, patch and input features.

## Optional scanner MCP server

Launch the absolute path to `voodoo-driver-native.exe` with the single argument `--mcp` as a stdio MCP server. It starts its own authenticated VDP session and private fixture. The default invocation still speaks binary VDP. The repository's `voodoo mcp` can inspect drivers connected to its Sidecar. This separate scanner session offers six tools for one disposable fixture only.

| Tool | Arguments | Result |
| --- | --- | --- |
| scan_fields | `{"mode":"exact","value":100}` or `{"mode":"changed"}` | Candidate field names and count. The differential modes also include unchanged, increased and decreased. |
| verify_score | `{}` | Verified masked anchor and current score |
| set_score | `{"score":126}` | Updated score and pending receipt count |
| undo_score | `{}` | Restored score and remaining receipt count |
| export_score_recipe | `{"score":325}` | Canonical mod.toml text in the toml field |
| apply_score_recipe | `{"toml":"..."}` | Validated score change with undo |

Run a short session from PowerShell 7 after building. The sequence finds the field, changes it, verifies the increase and restores the score. Closing stdin also unwinds outstanding edits.

```powershell
@(
  '{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"demo","version":"1"}}}'
  '{"jsonrpc":"2.0","method":"notifications/initialized"}'
  '{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"scan_fields","arguments":{"mode":"exact","value":100}}}'
  '{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"set_score","arguments":{"score":126}}}'
  '{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"scan_fields","arguments":{"mode":"increased"}}}'
  '{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"verify_score"}}'
  '{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"undo_score"}}'
) | & ./drivers/native/voodoo-driver-native.exe --mcp
```
