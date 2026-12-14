# Native VDP v1 fixture driver

From the checkout root on Windows x64 with Go 1.27 and MSYS2 UCRT64 installed, run

```powershell
& ./drivers/native/build.ps1
go run -mod=readonly ./.swarm/waves/demo native
go test -mod=readonly -count=1 -v ./drivers/native
```

Keep `voodoo-driver-native.exe` beside its `testdata/fixture/native-fixture.exe` tree. The Go driver starts this single child on demand after VDP authentication. The child has no address, bytecode, process or window selection API. It uses inherited private pipes. The shared Go session and process helpers live under [.swarm/waves/driverkit](../../.swarm/waves/driverkit).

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
| signature | `{}` | Resolve the unique heap score anchor and check it against the live pointer chain. |
| recipe.export | `{"score":325}` | Return a deterministic schema-3 mod.toml string. |
| recipe.apply | `{"toml":"..."}` or the manifest's pattern and score | Recheck the signature and return a score receipt. |

Input deliveries and elapsed time cannot be undone. The timer wrappers affect only this fixture. Closing it destroys the window and sampling thread. The exception handler accepts only the two known fault sites on the owner thread. The command thread is the sole caller of the aligned leaf. Flushed preimages for the leaf and score are private delete-on-close files. The associated memory ceases to exist when the child exits. The recipe contains no PID, address or network dependency. Host driver approval and path resolution still apply when installing a manifest outside the demo.
