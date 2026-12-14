# Wave 1 | Native

Four fresh workers handled the guarded leaf, clock and input, scanner and recipe, and fixture and QA. The parent integrated the Go adapter, persisted score preimages and added shared VDP process, wire, registry, demo and audit helpers. These live in .swarm/waves so no driver needs to import a sibling driver. They are compiled into each binary.

| Capability | Result | Observed evidence |
| --- | --- | --- |
| Fixed code and data updates | PASS | One aligned eight-byte fixture leaf, 7 to 42 and back. W^X transitions, compare/exchange and cache flush. The score uses a checked LONG exchange. Both write original bytes to flushed delete-on-close WAL files before changing memory. |
| VEH recovery | PASS | PID 20428 recovered from real exceptions 0xc000001d and 0xc0000005 with the exact prior bytes, value 42 and native.rollback notifications. Undo returned 7 and removed the handler. Process handles stayed 82 to 82 over 12 cycles. |
| Clock | PASS | QPC measured 0.2500x, 4.0000x and 1.0000x. GetTickCount64 measured 0.2512x, 4.0259x and 1.0049x in one run. Virtual Sleep, pause and a 37 ms step passed. |
| Input | PASS | The same-thread hidden Win32 window processed keydown, keyup and two clicks while both processes sampled the same cursor coordinates. Requires an accessible input desktop for GetCursorPos. |
| Scan and recipe | PASS | Four typed fields, exact and all four differential searches, pointer and masked offset check. A schema-3 mod.toml crossed PID 8884 to 18576 at different heap addresses. Score 100 to 325 to 100, tampered signature and receipt replay rejected. Frozen runtime.Stack.Install and UndoMod also ran against the live provider. |
| VDP and hygiene | PASS | Built executable passed raw wire and graph registry checks including bad credentials, invalid frames, EOF after mutation, CAS, LIFO, replay and concurrent reads. Only system imports in native-fixture.exe. No in-process DLL required. No remaining fixture processes or WAL files. |

## Reproduce in PowerShell at the checkout root

```powershell
& ./drivers/native/build.ps1
go run -mod=readonly ./.swarm/waves/demo native
$env:VOODOO_SDK_REQUIRED='1'
go test -mod=readonly -count=1 -race ./drivers/native ./sdk/vdp/conformance
go vet -mod=readonly ./.swarm/waves/... ./drivers/native
& ./.swarm/waves/audit.ps1 -Checkpoints 1
```

The native and reference suites passed in 10.830 s and 12.738 s with the Go race detector on the test processes. The standalone fixture and driver are regular optimized builds. See [the API](../../drivers/native/README.md) for individual commands.

The fixture owns its own code and state. The handler deliberately handles only the two known test cases. It cannot recover arbitrary control flow. Files live only as long as their disposable memory. VDP rollback is exercised directly and through the existing rule runtime. A user CLI profile or external bus was never modified. Input deliveries and elapsed time are observations, with no promised reversal of history. No blocker reached three attempts. The two C build fixes were explicit assembler padding and four-byte anchor initializers.
