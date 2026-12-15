# Voodoo runtime benchmarks

On this Windows laptop a steady-state VDP read took **186 µs** over a real child process's standard streams. An authenticated Sidecar echo took **365 µs** over loopback HTTP. These are local measurements with fixed payloads. No model, UI automation or external service participates.

## Reproduce

Run from the checkout root with Go 1.27 and Node on PATH. The Node benchmark uses the built-in WebAssembly engine. Without Node that row skips. PowerShell accepts the quoted benchmark flag shown below.

```sh
go test -bench=. -benchmem -count=3 ./internal/bench
go test -run '^$' -bench='^Benchmark(VDP|WAL|Sidecar|WASMInvoke)$' -benchmem -count=3 ./internal/bench
```

In PowerShell use `go test '-bench=.' -benchmem -count=3 ./internal/bench` for the first command. To collect the allocation, CPU and lock profiles in a scratch directory, first set `$out` to the absolute path of an existing empty directory. The following commands work in PowerShell or a POSIX shell.

```sh
go test -run '^$' -bench='^Benchmark(VDP|WAL|Sidecar)$' -benchmem -cpuprofile "$out/cpu.pprof" -memprofile "$out/alloc.pprof" -mutexprofile "$out/mutex.pprof" -o "$out/bench.test.exe" ./internal/bench
go tool pprof -top -nodecount=16 "$out/bench.test.exe" "$out/alloc.pprof"
go tool pprof -top -nodecount=16 "$out/bench.test.exe" "$out/cpu.pprof"
go tool pprof -top -nodecount=16 "$out/bench.test.exe" "$out/mutex.pprof"
```

Measured 2026-12-15 on Windows 11 Pro 10.0.26100, amd64, Intel Core i3-1215U (6 cores, 8 logical CPUs), 11.7 GiB usable RAM, Go 1.27.4, GOMAXPROCS 8, Node v26.13.0. Each column reports the median of three independent benchmark samples using the default Go benchmark duration, without race instrumentation or profiling. Go heap counts exclude child processes. Disk sync and process scheduling vary substantially across machines and runs.

## Transport, recovery and execution

| Workload | ns/op | B/op | allocs/op | Additional metric |
| --- | ---: | ---: | ---: | ---: |
| VDP write frame | 1862 | 112 | 1 | 48.87 MB/s |
| VDP read frame | 2067 | 224 | 5 | 44.03 MB/s |
| VDP stdio RPC | 186189 | 2298 | 31 | |
| WAL synced append | 3497217 | 8161 | 130 | 285.9 claims/s |
| WAL recover 8 | 12635818 | 37975 | 278 | 633.1 claims/s |
| Sidecar publish with no subscribers | 54.34 | 0 | 0 | |
| Sidecar control HTTP echo | 364873 | 11465 | 137 | |
| WASM invoke, 65,536 calls per batch | 501929 | 16 | 2 | 6.143 ns/call |

- The [transport benchmarks](../internal/bench/transport_test.go) encode or read one 91-byte framed `state.read`. The RPC starts the [Go lamp](../sdk/vdp/go/example/) and completes its handshake outside the timed loop. Each iteration reads and checks `lamp.power`.
- WAL append updates one claim in a temporary directory. Recovery prepares eight distinct claims with the timer stopped. Timing includes verification, reverse-order restoration, synced releases and rotation. Both use real disk writes.
- Idle publish measures the host bus dispatch path without listeners. Control calls separately exercise the HTTP client, loopback server, authentication, JSON and callback.
- The [WASM package](../internal/wasm/) instruments a module returning 42. V8 executes the exported function in a persistent process. The batch time includes pipe traffic and counter checks. The per-call number uses Node's monotonic clock around the JavaScript loop, including the call boundary and accumulation. Each batch checks both the result sum and the counter delta. Compilation, instantiation and a warm-up batch are excluded.

## Frame allocations before and after

The baseline used the same new workloads with the frame implementation from `505eee9`. The allocation profile attributed 192.52 MB directly to `WriteFrame`, another 45 MB to allocating buffers, and 77.51 MB to `readPayload` across the profiling run. Nearly all sampled mutex delay was in the Go runtime. The change reuses cleared scratch space for frames up to 1 KiB, keeps decoded fields independently owned, and discards grown buffers. Validation and single-write framing stay in place.

| Operation | Before B/op | After B/op | Before allocs/op | After allocs/op | Before ns/op | After ns/op |
| --- | ---: | ---: | ---: | ---: | ---: | ---: |
| Write | 288 | 112 | 3 | 1 | 1799 | 1862 |
| Read | 320 | 224 | 6 | 5 | 1900 | 2067 |
| Stdio RPC | 2567 | 2298 | 34 | 31 | 200506 | 186189 |

Write allocations dropped 61% by bytes and read allocations dropped 30%. Both isolated timings rose in this sample. The final RPC series ranged from 183 to 346 µs, so the latency difference alone is inconclusive.

## Other fixed workloads

The same run included the [runtime fixtures](../internal/bench/bench.go). The CLI's [historical results](../benchmarks/RESULTS.md) use a separate calibration loop. The two baselines below exclude capture, recognition, model calls and polling delays.

| Workload | ns/op | B/op | allocs/op |
| --- | ---: | ---: | ---: |
| Graph selector · 128 nodes | 7110 | 5496 | 4 |
| Stack transform · 3 mods | 1402 | 353 | 8 |
| Stack remove + reinstall · middle of 5 | 5257 | 2080 | 24 |
| Stack transform · 5 mods | 3096 | 545 | 12 |
| Stack transform · 10 mods | 4433 | 1025 | 22 |
| Branch checkout · 64 globals | 47978 | 17314 | 20 |
| Branch diff · 1 of 64 changed | 240 | 96 | 3 |
| WAL append + recover · 1 synced claim | 7748228 | 36241 | 324 |
| WASM decode · 1 function | 2172 | 1344 | 9 |
| WASM instrument + restore · 1 counter | 6493 | 3184 | 43 |
| Protobuf lossless round trip · 3 fields | 1656 | 1011 | 8 |
| Trace snapshot + correlate · 96 events | 26285 | 21504 | 4 |
| Wish verify + dispatch · in process | 51412 | 6204 | 109 |
| Expose dispatch · loopback HTTP | 363355 | 11386 | 130 |
| Polling baseline · JSON decode + selector | 245379 | 49885 | 141 |
| Screenshot baseline · 640 × 360 PNG encode | 9268598 | 1122368 | 25 |
