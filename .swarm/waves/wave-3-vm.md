# Wave 3 | VM

The four fresh workstreams covered JVMTI, CPython and CoreCLR, engine ABI harnesses, and live QA. The parent implemented the adapter, typed path resolver, write-ahead inverse journal integration, recipe binding and build orchestration. All five targets passed real subprocess VDP tests. Each test pins the process, exercises both static and instance fields, restarts with a persisted mod.toml, applies and rolls back 100 to 325 to 100 and tests runtime.Stack.UndoMod.

| Target | Observed behavior | Scope |
| --- | --- | --- |
| JVM 17 | PASS. PID 18288 enumerated 525 loaded classes. One tagged player (1447317553) retained score −123 and static level 14 through three JVMTI GC-finish events. Verified against Java's own reads. New PID 20316 replayed the recipe. | Startup agent DLL using JVMTI field tables, IterateThroughHeap, GetObjectsWithTags and JNI. Additional G1 and Serial probes each checked 64 collections. |
| CPython 3.14.6 | PASS. PID 9788 kept the same object and module edits through three collections. Each native observation checked GIL state false, true, false across the call. PID 10932 replayed. | In-process C adapter resolving python314.dll exports, observing the owned script through ctypes. An additional 64-collection probe passed. |
| CoreCLR 10.0.5 | PASS for cooperative diagnostics. PID 9520 advanced generation 0 to 2 with three actual collection counters and three runtime stop events, while its normal GCHandle resolved the same object. PID 16148 replayed. | The in-box compiler emitted IL. dotnet hosted it and reflection changed the fields. EventListener used the runtime GC provider. The native profiler variant was not used. A further 64-collection probe passed. |
| Unreal | PASS as ABI harness. PID 10064, four objects, seven typed fields, two chunks and 16 names in three blocks. PID 10144 replayed. | Reduced FUObjectArray, UObject, UClass, FProperty and FNamePool layouts in a self-compiled C++ process. |
| Unity | PASS as ABI harness. PID 8740, five mirrored objects, four classes and ten fields on two independent C++ scenes. PID 17376 replayed. | Reduced Mono and IL2CPP headers and domain/assembly/class/field tables, GameObject, Transform, Component traversal. |

Both ABI targets cross-check typed storage and assert full baseline at EOF. Tests cover integer range, boolean typing, finite binary32 including the largest round-tripping decimal 3.4028235e+38, overflow, underflow, invalid paths, LIFO and replay. Real collection completion and continuing object identity were observed. No claim about physical movement or retail engine compatibility is implied.

## Reproduce in PowerShell at the checkout root

```powershell
& ./drivers/vm/build.ps1
foreach ($b in 'jvm','python','dotnet','unreal','unity') { go run -mod=readonly ./.swarm/waves/demo vm $b }
$env:VOODOO_SDK_REQUIRED='1'
go test -mod=readonly -race -count=1 -v ./drivers/vm ./sdk/vdp/conformance
go vet -mod=readonly ./.swarm/waves/... ./drivers/vm
& ./.swarm/waves/audit.ps1 -Checkpoints 3
```

Final race-enabled tests passed in 16.854 s and 12.651 s for VM and SDK respectively. The process audit was clean. jvm-agent.dll and python-adapter.dll imported only Windows APIs, dotnet-fixture.dll imported mscoree.dll. No blocker reached three attempts.

Environment boundary for the optional profiling route is reproducible with `dotnet --version` (“No .NET SDKs were found.”) and `Test-Path C:\msys64\ucrt64\include\corprof.h` (False). No SDK or profiler was installed. See [VM usage](../../drivers/vm/README.md).
