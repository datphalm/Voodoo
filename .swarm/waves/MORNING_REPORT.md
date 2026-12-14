# Morning report | Universal VDP v1 drivers

**15 December 2026 · Windows amd64 · `feat/universal-drivers`**

All four drivers ran against their own disposable children. The ten saved [recipes](recipes/) cover one native target, three graphics backends, five VM or ABI targets and one loopback service. Each recipe can be replayed and undone offline. The two engine targets exercise reduced C++ ABI layouts. The local window installer still rejects driver manifests.

## Start here

Run these commands in PowerShell from the checkout root. The [preflight](wave-0-preflight.md) lists the exact installed tools. Use the existing JDK 17 in `JAVA_HOME`, UCRT64 under `C:\msys64\ucrt64`, the installed Vulkan loader and compiler, and the user CPython 3.14 installation. Keep the cursor still for the short Win32 input check. The build uses local dependencies. No SDK downloads are required on this host.

```powershell
& ./.swarm/waves/verify.ps1 -RaceChildren
& ./.swarm/waves/audit.ps1 -Checkpoints 4 -RequireBuild -RequireClean
```

[verify.ps1](verify.ps1) rebuilds all targets, runs vet, requires all five reference SDKs and checks the live driver and host tests. It rejects skipped tests and missing named results, compares fresh exports with all ten tracked documents after normalizing line endings, then replays each in a fresh session. The Go race detector covers the tests and, with `-RaceChildren`, the Go executables built by the driver and integration tests. Native C/C++ and managed runtimes retain their own checks. [audit.ps1](audit.ps1) checks the branch, scope, tag chain, child processes, WAL files, test directories, generated artifacts and DLL imports.

## Checkpoints

| Wave | Local tag | Commit | Evidence |
| --- | --- | --- | --- |
| 1 | `checkpoint/wave-1-native` | `ba30a3b` | [Report](wave-1-native.md) · [API](../../drivers/native/README.md) · [E2E](../../drivers/native/e2e_test.go) · [MCP](../../drivers/native/mcp_test.go) |
| 2 | `checkpoint/wave-2-gfx` | `d5f72db` | [Report](wave-2-gfx.md) · [API](../../drivers/gfx/README.md) · [E2E](../../drivers/gfx/e2e_test.go) |
| 3 | `checkpoint/wave-3-vm` | `7ebddba` | [Report](wave-3-vm.md) · [API](../../drivers/vm/README.md) · [E2E](../../drivers/vm/e2e_test.go) |
| 4 | `checkpoint/wave-4-net` | `9c48762` | [Report](wave-4-net.md) · [API](../../drivers/net/README.md) · [E2E](../../drivers/net/e2e_test.go) |

Commit `e7d6174` adds the cross-driver host test, native scanner MCP service, default implicit Vulkan discovery and saved recipes after the four checkpoints. Reproduce the final results from the branch tip. Each tag preserves the state of its own wave.

## Capability matrix

PASS means a live check passed within the named scope. PARTIAL identifies a narrower integration or an ABI harness. SKIPPED_MISSING_TOOLCHAIN identifies an unavailable optional implementation. BLOCKED identifies an entry point the frozen host explicitly rejects.

### Native

| Feature | Status | Evidence and limits |
| --- | --- | --- |
| Atomic code and data changes | PASS | A single aligned eight-byte leaf returned 7 → 42 → 7. The child flushes and verifies the preimage before changing its executable page, uses a checked exchange and flushes the instruction cache. The score has a separate flushed preimage and atomic LONG exchange. |
| Vectored exception recovery | PASS | Both illegal instruction and access violation restored the active bytes and resumed at the known leaf. The same PID returned 42 after each fault. The VDP event was `native.rollback`. Explicit undo restored 7 and removed the handler. Only the two controlled fault sites on the owning thread are eligible. |
| QPC, GetTickCount64, Sleep, pause and step | PASS | The fixture's timing wrappers measured 0.2500× and 4.0000× by QPC, with 0.2490× and 4.0255× tick samples. A paused 37 ms step, virtual sleep, monotonic transitions and 1.0000× after undo passed. |
| Window-scoped input | PASS | A message-only window received keydown, keyup and two clicks. Both processes checked unchanged cursor coordinates. This requires access to the input desktop. |
| VDP and MCP scanning | PASS | Exact, changed, unchanged, increased and decreased modes operate on four declared heap and static fields. The scanner verifies one anchor against the live score pointer chain and masks the four offset bytes. Six tools run through the separate [stdio MCP server](../../drivers/native/README.md#optional-scanner-mcp-server). |
| Relocatable [score recipe](recipes/native/mod.toml) | PASS | A fresh PID and heap address recovered the score by pattern, then 100 → 325 → 100. A tampered pattern and receipt replay failed. The recipe is limited to the verified score field. |

### Graphics

| Feature | Status | Evidence and limits |
| --- | --- | --- |
| DX11 WARP and HLSL | PASS | Hidden swapchain, D3DCompile from d3dcompiler_47.dll and a 1,024-pixel staging readback. The fixture counts Present, Draw, DrawIndexed, PSSetShader and RSSetState at its own call sites. It restored the original COM shader and rasterizer. No device removal occurred and the final device release returned zero. |
| Vulkan layer and SPIR-V | PASS | The loader discovered VK_LAYER_VOODOO_live through the child's VK_IMPLICIT_LAYER_PATH. Disabling the manifest prevented loading. The explicit fallback also reloaded and undid a shader. Live glslc compilation, module and pipeline creation, 103 observed binds in 103 frames, offscreen readback and balanced teardown passed. |
| OpenGL | PASS | WGL 3.3, live fragment compilation and linking, polygon mode, a 4,096-pixel RGBA8 FBO and glReadPixels. Program identity returned from 3 → 4 → 3. |
| Wireframe, rollback and recipe replay | PASS | All three backends read exact RGBA [255,0,0,255] → [0,255,0,255] → [255,0,0,255]. Wireframe left an interior sample black. Undo checked the original resource identities and full framebuffer hash. Invalid shader compilation preserved the active pipeline. |

Vulkan and OpenGL used Intel UHD Graphics. WARP used software rendering. The workstation was left in its existing desktop state. No locked-desktop or hardware-independent guarantee is implied. Use trusted, self-contained fragment shaders only.

### Managed runtimes and ABI harnesses

| Feature | Status | Evidence and limits |
| --- | --- | --- |
| JVM 17 | PASS | A startup JVMTI agent enumerated 525 loaded classes, inspected fixture class fields and re-resolved one tagged player through JNI. Java independently observed the writes through three GC-finish events. |
| CPython 3.14.6 | PASS | The native adapter resolved python314.dll exports at runtime. Module and object writes survived three collections. GIL samples were released → held → released and the original weak reference stayed live. |
| CoreCLR 10.0.5 | PASS | Framework64 csc.exe emitted IL hosted by dotnet. Reflection, a normal GCHandle, weak reference and runtime EventListener verified edits across three collections with three GC-stop events and generation 0 → 2. |
| Native ICorProfiler attachment | SKIPPED_MISSING_TOOLCHAIN | `dotnet --list-sdks` returned no entries. `dotnet --version` printed “No .NET SDKs were found.” `Test-Path C:\msys64\ucrt64\include\corprof.h` returned False. The managed diagnostics route above ran successfully. |
| Unreal ABI | PARTIAL | The self-compiled C++ harness passed traversal and reversible edits for two FUObjectArray chunks, UObject, UClass, FProperty and FNamePool. Four objects, seven fields and 16 names were observed. Full engine compatibility is unverified. |
| Unity ABI | PARTIAL | The C++ harness passed traversal and mirrored edits across reduced Mono and IL2CPP domain, assembly, class and field tables, GameObject, Transform and Component hierarchies. Five objects and ten fields were observed. Full engine compatibility is unverified. |
| Typed graph, GC continuity, undo and recipes | PASS | All five fixtures passed path lookup, type and range checks, writes, undo and fresh-process replay. The three managed targets retained object identity and field values across GC. Physical relocation was not measured. |

### Pinned loopback TLS

| Feature | Status | Evidence and limits |
| --- | --- | --- |
| Certificate identity | PASS | An ephemeral 127.0.0.1 listener generated a fresh in-memory key and leaf. Schannel and OpenSSL each observed the actual SHA-256 and rejected a one-bit pin mismatch with zero application writes. All four normal clients verified the expected leaf. |
| Plaintext observation | PASS | The clients compared pre-encryption buffers and post-decryption echoes using direct SSPI EncryptMessage and DecryptMessage, and dynamically resolved OpenSSL SSL_write and SSL_read. No trust-store or proxy changes. |
| HTTP/1.1 JSON and WebSocket | PASS | Exact top-level string replacements preserve unmatched JSON bytes, including 9007199254740993. Content-Length, masking, UTF-8 lengths and the 125/126-byte boundary were checked. Oversized batches failed before a send. Scope is TLS 1.2, one bounded POST or complete text frame at a time. |
| Tracing, rules and [recipe](recipes/net/mod.toml) | PASS | Trace subscriptions, disabling and restoring tracing, add, remove, reverse undo and replay on new pinned connections passed. Undo changes subsequent traffic. Previously delivered messages and input events cannot be withdrawn. |
| Concurrent traffic and journal capacity | PASS | 64 batches produced 256 verified echoes on the same four sockets. Eight additional requests overlapped rollback. Each batch used one rules snapshot. All 4,096 pending receipts unwound and the extra write was rejected before mutation. |

## Protocol, host integration and recovery

| Area | Status | Evidence and boundary |
| --- | --- | --- |
| VDP v1 | PASS | [Frozen conformance](../../sdk/vdp/conformance/) exercised Go, Python, TypeScript, Rust and C++20 reference implementations. The separate [binary contract tests](driverkit/verify/contract.go) ran on all ten target configurations using the actual host and registry. They cover bad authentication, fragmented and invalid frames, IDs, stale revisions, reverse undo, replay rejection, EOF, damaged input and broken replies after a mutation. |
| Subscriptions | PASS | Native and net expose paired subscribe and unsubscribe methods with selector, cell and topic filtering. Tests exercise the 64-subscription limit. Graphics and VM expose snapshots and reject unsupported subscriptions. |
| Private CLI and sidecar | PASS | [TestIsolatedHost](integration/host_test.go) built the frozen CLI and used a temporary profile and ephemeral sidecar. The test connected all four providers together with DX11 and JVM selected. List, query, read, write, stale-write rejection, invoke, disconnect and `undo local` passed. The ownership WAL went 4 → 3 → 0. Process handles confirmed clean exits for four providers and eight fixture processes in each of two sessions. |
| Recipes and rule runtime | PASS | Each driver accepted its canonical schema-3 document on fresh state. The real rule engine also ran Install and UndoMod using a resolver restricted to the verified live provider. The CLI replayed four documents through `graph invoke` with `recipe.apply` after reconnecting. No AI call or user-supplied executable was needed. |
| Direct `voodoo apply … local` | BLOCKED | [The window installer](../../internal/session/native.go) requires an authorized process and window, then rejects driver entries with “expected a local declarative manifest without page or driver entries”. Use the replay commands below. [Session control](../../internal/session/control.go) strips individual undo IDs from graph responses. The CLI test uses disconnect or workspace undo. Direct VDP clients retain individual receipts. |
| MCP and voodoo.bus | PARTIAL | The frozen MCP endpoint passed `inspect_vdp` and provider-scoped `query_graph` for all four. The scanner's six interactive tools have their own fixture session. The authenticated legacy bus delivered `native.rollback` at sequence 1 and four `net.trace` events at 2–5. Sequence restarted at 1 in the fresh workspace. That socket carries sequence summaries only. Structured data is available through VDP subscriptions. |

All four binaries compile the shared [session](driverkit/session.go) and [child process](driverkit/child.go) helpers into their own executable. Authentication precedes lazy startup. Only private standard streams and fixed fixture-relative paths are used for child control. The VM selects installed runtimes to host the local fixture code. Child environments exclude VDP credentials. No interface accepts an arbitrary target PID, window, process memory range or network endpoint.

The SDK journal reserves an inverse before each reversible change and unwinds newest first. Native byte snapshots are delete-on-close files scoped to the fixture lifetime. Graphics retains the original live resources. Managed undo re-resolves typed paths. Network undo restores immutable rule sets and tracing state. These changes end with the disposable processes. There is no recovery promise for unrelated programs, already elapsed time or effects that have left a process.

## Rebuild and run individual targets

Use a fresh PowerShell session at the repository root. The driver executables expect their generated `testdata/fixture` trees alongside them. Test runs create their own isolated builds.

```powershell
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
$env:VOODOO_SDK_REQUIRED = '1'

& ./drivers/native/build.ps1
go test -mod=readonly -race -count=1 -v ./drivers/native
go run -mod=readonly ./.swarm/waves/demo native

& ./drivers/gfx/build.ps1
go test -mod=readonly -race -count=1 -v ./drivers/gfx
foreach ($backend in 'dx11','vulkan','opengl') {
    go run -mod=readonly ./.swarm/waves/demo gfx $backend
}

& ./drivers/vm/build.ps1
go test -mod=readonly -race -count=1 -v ./drivers/vm
foreach ($backend in 'jvm','python','dotnet','unreal','unity') {
    go run -mod=readonly ./.swarm/waves/demo vm $backend
}

& ./drivers/net/build.ps1
go test -mod=readonly -race -count=1 -v ./drivers/net
go run -mod=readonly ./.swarm/waves/demo net

go vet -mod=readonly ./drivers/... ./.swarm/waves/...
go vet -mod=readonly ./drivers/net/testdata/fixture/server.go
go test -mod=readonly -race -count=1 -v ./sdk/vdp/conformance
go test -mod=readonly -race -count=1 -v ./.swarm/waves/integration
```

The [demo](demo/main.go) selects a known executable from the command line. `-export` prints the canonical document. [Replay](demo/replay.go) reads the corresponding checked-in example and expects its exact sample outcome. Native and VM scores go from 100 to 325 and back. Graphics goes from red to green and back. Network verifies the original, transformed and restored echoes on all four clients.

```powershell
$cases = 'native','gfx-dx11','gfx-vulkan','gfx-opengl','vm-jvm','vm-python','vm-dotnet','vm-unreal','vm-unity','net'
foreach ($case in $cases) {
    $demoArgs = $case -split '-'
    go run -mod=readonly ./.swarm/waves/demo -export @demoArgs
    go run -mod=readonly ./.swarm/waves/demo -replay @demoArgs
}
```

## Final verification record

The full `-RaceChildren` sweep on the code in `407c092` passed. The reference suite recorded **116** passing test and subtest events. The driver and integration suites recorded **85**. No named test was skipped. These counts include parent tests. The demo, driverkit and verify packages are helpers exercised by the suites. The ten ordinary demos also completed successfully.

| Package | Time | Result |
| --- | ---: | --- |
| Frozen SDK conformance | 11.000 s | PASS |
| Native | 23.003 s | PASS |
| Graphics | 39.007 s | PASS |
| Network | 39.285 s | PASS |
| VM | 43.264 s | PASS |
| Isolated CLI, MCP and bus | 53.497 s | PASS |
| Vet, 10 export comparisons and 10 fresh replays | — | PASS |

The measurements in the matrix come from verbose runs on the same host. In one run, post-warmup process handles stayed at 153 for WARP, 169 for Vulkan, 220 for OpenGL, 128 per Schannel client and 92 per OpenSSL client. The TLS clients' private byte counts were flat across the 64 measured batches. These finite samples and resource release checks cannot prove leak freedom for every workload.

The final audit found zero matching driver or fixture processes, leftover WAL files or isolated test directories. The Vulkan layer, JVMTI agent and Python adapter imported only KERNEL32 and Windows UCRT APIs. The managed fixture imported mscoree.dll. All four passed the objdump check for forbidden libgcc_s, libstdc++ and libwinpthread DLL dependencies. The OpenSSL client uses the installed OpenSSL libraries. No Windows trust store, proxy, registry key or global Vulkan layer was changed.

Local `main` remains at `42499e4d3ff1cb9382f185408fdb6a6e21a5339d`. The diffs for `cmd/`, `internal/`, `sdk/`, `docs/`, `go.mod` and `go.sum` are empty. Only the four driver trees and `.swarm/waves/` were changed. No generated binaries were committed. All four checkpoint tags remain in order. No merge or push was performed. No blocker reached three failed fixes.

## Next-session integration checklist

- [ ] Register trusted absolute paths for the four built executables and their companion fixture files. Keep the existing driver approval and ownership checks. Select a single graphics and VM backend per provider ID.
- [ ] Add an approved driver-manifest installation path for local VDP workspaces. Keep window installation separate. Exercise each saved document through that entry point and verify per-mod undo and crash recovery claims.
- [ ] Decide how to expose individual rollback operations to CLI users without leaking provider receipt IDs. Preserve disconnect and workspace cleanup as fallbacks.
- [ ] Bind the six scanner MCP operations to an authorized existing native session if shared state is required. Keep the current standalone mode for isolated runs.
- [ ] Define the bus payload and redaction policy before forwarding structured events. Preserve sequence-only compatibility and keep plaintext traces private to the authorized session.
- [ ] Re-run the isolated host test and the full offline sweep after integration. Require separate validation before making any claim about other runtime versions, engine layouts or locked desktops.
