# Pinned loopback TLS fixture driver

Run these commands in PowerShell from the checkout root with Go 1.27, UCRT64, and its OpenSSL 3 development files installed.

```powershell
& ./drivers/net/build.ps1
go run -mod=readonly ./examples/drivers/demo net
go test -mod=readonly -count=1 -v ./drivers/net
```

Keep the executable beside its generated `testdata/fixture` tree. The first query or network action starts an ephemeral TLS 1.2 server bound to `127.0.0.1:0`. Its private key is generated in memory. The driver passes the exact leaf SHA-256 to four disposable clients over private startup pipes. Each pins the server before sending application data. Schannel uses SSPI directly. OpenSSL resolves SSL_read and SSL_write from the loaded UCRT64 OpenSSL 3 DLL. No machine certificate or proxy configuration is needed.

One persistent client per combination of `schannel` or `openssl` and `http` or `ws` collects the buffers immediately before encryption and after decryption. The only available application endpoints are the fixture's echo POST and WebSocket. The VDP interface accepts no host, port, pin, raw stream or process argument.

## VDP interface

Use the local node `loopback`, scoped to `net/loopback` in the host. Read `server` for the thumbprint, port, connection counts and request totals. Read `clients` for PID, pin, handle count and API counters. The writable `rules` array initially has no entries. `tracing` defaults to true. While enabled the last four exchanges are kept in `trace` and sent to matching `net.trace` subscribers. Disabling tracing pauses history and notifications. Each explicit exchange still returns its own observations. Use only synthetic fixture data.

| Action | Example JSON arguments | Result |
| --- | --- | --- |
| pin.reject | `{"backend":"openssl"}` | A fresh child tests one incorrect digest and returns the actual observed leaf digest, rejection reason and application write count. |
| exchange | `{"backend":"schannel","protocol":"http","body":"{\"message\":\"hello\"}"}` | Original, sent and received JSON strings plus byte counts, API counters and identity |
| batch | `{"body":"{\"message\":\"hello\"}"}` | Concurrent echoes over all four connections |
| rule.add | `{"field":"message","from":"hello","to":"new text","scope":"both"}` | Append a rule and return an undo receipt |
| rule.remove | `{"index":0}` | Remove by zero-based index and return an undo receipt |
| recipe.export | `{}` | Return a schema-3 mod.toml string for the active rules without ephemeral identities |
| recipe.apply | `{"toml":"..."}` | Validate and replace rules with undo. The manifest also supplies the direct rules argument. |

A rule matches one top-level string field by exact value. Scope is `http`, `ws` or `both`. Up to 16 non-overlapping rules fit within 8,192 aggregate UTF-8 bytes of field names and values. The input and transformed body are each limited to 8,192 bytes. Only one complete masked client text frame or one Content-Length HTTP/1.1 JSON POST is accepted. The transformer preserves unrelated JSON text, including exact integers, and recomputes the relevant byte lengths. Missing, duplicate or invalid framing is rejected. The WebSocket client checks the upgrade nonce.

The bridge stages and validates all four frames before committing a batch. Already sent application messages are irreversible. Rollback restores rules for subsequent messages, leaving TLS sessions connected. In-flight batches see one rule snapshot. Transport errors are reported without retrying a partially sent message. EOF or close releases all streams and the listener.
