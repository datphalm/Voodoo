# Wave 2 | Graphics

Four fresh workers implemented WARP, a Vulkan layer, WGL, and graphics QA. The parent handled the shared Go VDP adapter, source validation, glslc invocation, schema-3 documents, demos, final resource checks and DX11 linker correction. All three targets passed separate rebuilt-child tests and the full suite. The tests pinned each child by process handle and executable path.

| Backend | Real framebuffer evidence | Restoration and cleanup |
| --- | --- | --- |
| DX11 WARP | PASS. PID 3588 rendered 1,024 pixels red, green, then red. The red hash returned to d9f0ab0040382b25. Wireframe exposed black inside the triangles. 104 Draw, DrawIndexed and Present calls and 37 sets of each state. | Original COM shader and rasterizer restored. Device removal check passed and the last device release returned zero. Handles 153 to 153 after warm-up. |
| Vulkan | PASS. PID 17804 changed 1,024 pixels from red to green to red on Intel UHD Graphics. The real VK_LAYER_VOODOO_live DLL saw 103 binds across 103 frames. | Both original pipeline and shader returned. 19/18 pipeline creates/destroys and 11/9 module creates/destroys before teardown, then balanced at exit. Handles 198 to 198. The worker's additional 128-cycle validation run reported no diagnostics. |
| OpenGL | PASS. PID 20324 used WGL 3.3 and a 4,096-pixel RGBA8 FBO. Full red to green to red, program 3 to 4 to 3. | GL release checks and repeated swaps passed. Handles 220 to 220 after warm-up. The Intel driver can fluctuate by four worker handles. |
| VDP and schema-3 replay | PASS for each. Invalid shader compilation preserved the active pipeline. Reverse receipts, stale writes, tampered manifest rejection, EOF and close with outstanding edits, second child replay, runtime.Stack undo and wire/registry checks passed. | Shader resources stay in a child-local LIFO journal. The Go session checks resource IDs and the complete framebuffer hash on undo. |

## Reproduce in PowerShell at the checkout root

```powershell
& ./drivers/gfx/build.ps1
foreach ($b in 'dx11','vulkan','opengl') { go run -mod=readonly ./.swarm/waves/demo gfx $b }
$env:VOODOO_SDK_REQUIRED='1'
go test -mod=readonly -race -count=1 -v ./drivers/gfx ./sdk/vdp/conformance
go vet -mod=readonly ./.swarm/waves/... ./drivers/gfx
& ./.swarm/waves/audit.ps1 -Checkpoints 2
```

The combined checks passed in 17.572 s for the driver tests and 13.654 s for the SDK. No remaining fixture processes. The first static-link arrangement still imported libwinpthread-1.dll on C++ executables. Loading the entire static pthread archive before g++ added the default runtime fixed this. The layer uses C and -static-libgcc. Its objdump imports contain only KERNEL32 and Windows UCRT APIs. No blocker exceeded the circuit breaker.

At this checkpoint the child used VK_LAYER_PATH and VK_INSTANCE_LAYERS to opt in explicitly. Final integration also tested implicit discovery via VK_IMPLICIT_LAYER_PATH, now the default. The original mode remains available with -vk-explicit. The layer manifest is never installed globally. DX11 counts are taken at the fixture's call sites. WARP is software rendering. WGL and Vulkan used the actual local Intel driver. These runs did not lock the workstation or alter any desktop state. See [graphics usage](../../drivers/gfx/README.md).
