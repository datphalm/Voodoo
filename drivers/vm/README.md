# VM VDP v1 fixture driver

Build from the checkout root on Windows x64. Each backend is compiled and exercised in its own child process. The Go bridge never accepts a PID, executable name, native address, class name, or library path from VDP.

```powershell
& ./drivers/vm/build.ps1
foreach ($b in 'jvm','python','dotnet','unreal','unity') {
    go run -mod=readonly ./examples/drivers/demo vm $b
}
go test -mod=readonly -count=1 -v ./drivers/vm
```

For a single backend pass `-Backend python` or another name to build.ps1 and `-backend python` to the executable. JVM is the default. Keep the built executable next to its `testdata/fixture` directory. The [build script](build.ps1) uses Go 1.27 and MSYS2 UCRT64 in `C:\msys64\ucrt64`. For the managed backends, set `JAVA_HOME` to JDK 17, install 64-bit CPython 3.14 with its headers in `%LOCALAPPDATA%\Programs\Python\Python314`, and install .NET Runtime 10 or 8 with the .NET Framework 4 x64 C# compiler.

| Backend | Observable state | How identity is checked |
| --- | --- | --- |
| jvm | JDK 17 class and instance fields via a startup JVMTI agent and JNI | Re-resolve the tagged Player on every call and compare the object with Java's own reference. Require a GarbageCollectionFinish event. |
| python | CPython 3.14 module and instance attributes via dynamically resolved C API | Check the original weak reference, native and Python reads, full GC count and GIL state before, during and after the native call. |
| dotnet | Reflected static and instance fields under CoreCLR | Normal GCHandle, a separate weak reference, collection counters and the runtime EventListener GC-stop callback. The local Framework64 C# compiler emits IL. dotnet hosts it on an installed CoreCLR 10 or 8 runtime. |
| unreal | Reduced ABI conformance harness with two object chunks, FNamePool, UObject, UClass and linked FProperty tables | Resolve field class and offset against typed C++ storage. Validate the exact baseline on exit. |
| unity | Reduced ABI conformance harness with independent Mono and IL2CPP scenes | Traverse each assembly, class and field table and the GameObject, Transform and Component hierarchy. Compare the two layouts' logical trees and mirror each typed write. |

The ABI fixtures establish behavior for their declared layouts only. There is no retail engine compatibility claim. The CLR uses in-process diagnostics, without profiler attachment. The GC checks establish object continuity through actual collections. They do not measure physical relocation.

## Launch a self-built Counter

On Windows amd64, build [the clean targets](../../examples/drivers/targets/) into a disposable directory. The JVM and CPython adapters can run the unmodified `Counter.class` and `counter.py` from this directory. The adapters expect a single-file program whose main function returns with an integer `level` and a single live `player` with integer `score`. The samples finish initialization with level 7 and score 107. The VM stays alive for inspection after main returns.

Supply the absolute file name and its independently reviewed SHA-256 to the driver at startup. The first authenticated query verifies and pins the file until the session closes. Only use self-built targets you trust. The digest checks file identity and the code runs with your user privileges. Launch flags are excluded from exported recipes.

| Backend | Startup flags after the VDP command separator | Live access |
| --- | --- | --- |
| JVM | `-backend jvm -launch C:\dev\scratch\Counter.class -allow-sha256 <digest>` | The JVMTI startup agent inspects the single Counter class loaded from approved bytes. JNI reads and writes both fields and re-resolves the tagged instance after each collection. |
| CPython | `-backend python -launch C:\dev\scratch\counter.py -allow-sha256 <digest>` | The isolated interpreter runs the script in its own `__main__` module. The adapter acquires the GIL and reads and writes the live objects through the C API. |

For an automated check, run `go test -race -count=1 -run TestApprovedCounter ./drivers/vm`. It compiles both bridges, checks digest rejection and file pinning, mutates both fields, forces three collections, undoes both changes and verifies process exit and target file integrity.

## Session operations

Use `graph.query` to list the live nodes. `root` exposes read-only `pid`, `backend`, `evidence` and `collections`, plus writable `level` (initially 7). `player` exposes writable `score` (initially 100). Both integers are signed 32-bit. The engine harnesses also expose booleans and binary32 transform coordinates. Each node has a stable path. Call `state.write` with an optional expected revision. Changes are journaled by path and typed value. Undo verifies the live postimage, then restores and reads back the original. Roll back newest first.

Invoke these actions on the local `root` node. Registry clients use `vm/root`.

| Action | Example arguments | Result |
| --- | --- | --- |
| lookup | `{"path":"/root/player/score"}` | Node, field, type, writability and current value |
| gc | `{}` | Updated runtime evidence, on the three managed targets only |
| batch | `{"writes":[{"path":"/root/level","value":8},{"path":"/root/player/score","value":205}]}` | Apply distinct typed fields in one child command and return one undo receipt. |
| recipe.export | `{"path":"/root/player/score","value":325}` | Deterministic schema-3 mod.toml for the selected backend |
| recipe.apply | `{"toml":"..."}` | Re-resolve the field in the current child and return an undo receipt. Also accepts direct path and value from the apply rule. |

### Atomic writes and watches

The driver resolves 1–32 distinct writable paths against a single snapshot. The managed examples expose two such paths. The fixture validates the batch before committing it. Rollback checks every expected value and restores the full set in one operation. A failed validation has no receipt and leaves the fields unchanged. This atomicity covers the cooperative fixture's command stream.

Subscribe with VDP v1 `state.subscribe` and a filter such as the following. Use the same ID with `state.unsubscribe` to stop the watch.

```json
{"id":"scores","filter":{"selector":{},"topics":["vm.watch"],"cells":[{"node":"player","name":"score"}]}}
```

The driver emits a `vm.watch` notification for each changed field on commit and rollback. The notification includes the revision and undo direction. Use `state.read` to fetch the value. These notifications cover writes through the adapter, including recipes. They do not poll unrelated processes.

### Additional fields in the Unreal and Unity fixtures

| Path | Type | Example value |
| --- | --- | --- |
| `/root/player/displayName` | UTF-8 string, at most 256 bytes | `"Sky 🌊"` |
| `/root/player/transform/velocity` | FVector or Vector3, three finite binary32 values | `[1.5,0,-2]` |
| `/root/player/active` | Boolean | `false` |
| `/root/player/loadout` | Fixed array of four int32 values | `[2,3,4,5]` |
| `/root/player/inventory` | Dynamic array of up to 32 int32 values | `[]` |
