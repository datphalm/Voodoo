# Voodoo local measurements

go1.27.4 · windows/amd64 · GOMAXPROCS=8 · `voodoo bench --n 1000 --runs 3` (3-run median)

| Operation | Iterations | ns/op |
| --- | ---: | ---: |
| Graph selector · 128 nodes | 1000 | 4050.1 |
| Stack transform · 3 mods | 2000 | 1498.8 |
| Stack remove + reinstall · middle of 5 | 1000 | 2509.6 |
| Stack transform · 5 mods | 1000 | 2286.7 |
| Stack transform · 10 mods | 1000 | 4628.9 |
| Branch checkout · 64 globals | 1000 | 30911.8 |
| Branch diff · 1 of 64 changed | 1000 | 10123.7 |
| WAL append + recover · 1 synced claim | 1000 | 2775164.2 |
| WASM decode · 1 function | 4000 | 673.4 |
| WASM instrument + restore · 1 counter | 1000 | 3309.5 |
| Protobuf lossless round trip · 3 fields | 4000 | 664.0 |
| Trace snapshot + correlate · 96 events | 1000 | 9756.1 |
| Wish verify + dispatch · in process | 1000 | 16569.3 |
| Expose dispatch · loopback HTTP | 1000 | 86580.6 |
| Polling baseline · JSON decode + selector | 1000 | 100746.1 |
| Screenshot baseline · 640 × 360 PNG encode | 1000 | 3949504.4 |

One warm-up per row. The iteration count doubles until at least 2 ms of measured work or 1,048,576 iterations. Setup is excluded. The WAL uses a private temporary directory and real disk sync.

Expose posts over authenticated loopback HTTP. Wish revalidates and dispatches a compiled manifest to the same local bus callback. Neither invokes a model. The baselines time one JSON snapshot poll and PNG encoding of a fixed synthetic frame. They exclude capture, polling delays, recognition and model time, so these rows do not measure end-to-end speedups.
