# Wave 4 | Network

Four fresh workers split Schannel and OpenSSL across two transports, the protocol transforms and parser QA across a third, and server plus live QA across the fourth. The parent implemented the shared client, VDP bridge, batch staging, rule inversion, trace events, recipes and integration.

| Capability | Result | Evidence |
| --- | --- | --- |
| Verified TLS | PASS | Server PID 1656 on 127.0.0.1 port 51409 generated its own RSA certificate. Schannel PID 13920 and OpenSSL PID 12256 independently rejected a one-bit wrong SHA-256 before any application write. Four clients verified the actual leaf. |
| Plaintext | PASS | Schannel observes EncryptMessage and DecryptMessage in the fixture's own SSPI transport. OpenSSL reads and writes via dynamically resolved symbols. The transport checks that the observed plaintext matches the request and actual echo. |
| Transforms | PASS | HTTP Content-Length, UTF-8 JSON string replacement, 125/126-byte WebSocket boundaries, masked frames, nested data and exact 9007199254740993 preserved. Oversize outputs cancel staged requests before any socket write. |
| Concurrency and undo | PASS | 64 batches, 256 verified echoes on the same four connections. The additional mixed traffic test overlaps eight requests with rollback. Each batch observes a consistent rules snapshot. Two 5.15-second idle intervals also passed in the worker's probe. |
| Resource checks | PASS | Schannel PIDs 8764 and 13484 stayed at 128 handles. OpenSSL PIDs 11068 and 18372 stayed at 92. Private commit was flat across those samples. Separate worker runs saw up to 12 KiB growth. Active connection count and listener shutdown were checked and process exits verified. |
| VDP and replay | PASS | Trace delivery and disabling, CAS, LIFO and rejected replay, registry and raw frames. A fresh PID 12228 used a new certificate and replayed the same saved recipe, including runtime.Stack undo. |

## Reproduce in PowerShell at the checkout root

```powershell
& ./drivers/net/build.ps1
go run -mod=readonly ./.swarm/waves/demo net
$env:VOODOO_SDK_REQUIRED='1'
go test -mod=readonly -race -count=1 -v ./drivers/net ./sdk/vdp/conformance
go vet -mod=readonly ./.swarm/waves/... ./drivers/net
go vet -mod=readonly ./drivers/net/testdata/fixture/server.go
& ./.swarm/waves/audit.ps1 -Checkpoints 4
```

No blockers reached three attempts. The initial objdump inspection of the Go server identified a table in .zdebug_info and listed no DLLs. The server now uses -ldflags=-compressdwarf=false to expose its real kernel32.dll import. OpenSSL's stalled-handshake test initially revealed a Winsock timeout issue. WSA_FLAG_OVERLAPPED fixed it, with termination after 2.01 seconds. The native clients and OpenSSL libraries pass the static language runtime audit.

SSPI is used directly for access to the plaintext buffers. This is a fixture-specific implementation for one HTTP/1.1 POST or complete WebSocket text message at a time. It never configures the OS trust store, registry or a proxy. Reversibility applies to the rule set and tracing state. No network effect already sent can be retracted. Resource checks are finite observations. See [network usage](../../drivers/net/README.md).
