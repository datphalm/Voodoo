# Graphics VDP v1 fixture driver

Each session owns one renderer. Build and run from the checkout root in PowerShell.

```powershell
& ./drivers/gfx/build.ps1
go run -mod=readonly ./examples/drivers/demo gfx dx11
go run -mod=readonly ./examples/drivers/demo gfx vulkan
go run -mod=readonly ./examples/drivers/demo gfx opengl
go test -mod=readonly -count=1 -v ./drivers/gfx
```

Use `-Backend dx11`, `-Backend vulkan` or `-Backend opengl` with the build script for an individual target. Keep `voodoo-driver-gfx.exe` and the generated `testdata/fixture` tree together. Pass the chosen `-backend` flag to the driver. The default is dx11. The host and build scripts use the local Go module, UCRT64 toolchain and, for Vulkan, the installed glslc.

The local node `pipeline` exposes `backend`, `pid`, `pixel`, `frames`, `shaderId`, `wireframe`, `depth`, `handles` and `stats`. A snapshot submits an actual draw and reads the RGBA8 framebuffer. Read `stats` or query the node for a coherent frame. Frame counters and handle samples can change between reads. The `wireframe` cell accepts a boolean. The driver verifies the stack position and resource identities before undo.

| Backend | Live operation | Verification |
| --- | --- | --- |
| dx11 | Hidden WARP swapchain, D3DCompile main ps_5_0, PS and rasterizer COM references | Draw and DrawIndexed, staging texture before Present, device status and final reference count |
| vulkan | Process-scoped VK_LAYER_VOODOO_live, glslc via stdin, fragment SPIR-V 1.0 with output location 0 | Device-local offscreen target, transfer readback, layer counts for creation, binding and destruction |
| opengl | WGL 3.3 core context, linked fragment program, polygon mode | RGBA8 framebuffer, glReadPixels and program release checks |

For DX11, `-backend dx11 -launch <absolute-host.exe> -allow-sha256 <reviewed-host-digest>` runs the same renderer in the separately compiled [extension host](../../examples/drivers/targets/host.cpp). That host explicitly loads `voodoo-gfx-dx11-rt.dll` from the driver bundle. The extension owns its own WARP device, hidden window and pipeline. Commands and readback travel on private inherited pipes. The host must support this plug-in interface.

For `action.invoke`, target `pipeline`. Both `shader.push` and `recipe.export` take `{"source":"..."}`. Shader push returns an undo receipt. Export returns a schema-3 mod.toml with the chosen backend and source. Send the document to `recipe.apply` as `{"toml":"..."}`. The rule engine can invoke the same action directly with its source object. Treat shader code as trusted. The fixture accepts a self-contained fragment shader up to 16 KiB, with an optional version line, no additional preprocessor directives and no external descriptors. Export enforces the frozen 64 KiB limit after escaping. Compilation occurs when applying a shader. An invalid compilation leaves the prior shader and receipts intact.

The DX11 counters wrap calls made by the fixture. By default Vulkan uses implicit discovery via `VK_IMPLICIT_LAYER_PATH` scoped to the renderer. The loader finds the manifest and the fixture requests no layer by name. On older loaders, pass `-backend vulkan -vk-explicit` to use child-only `VK_LAYER_PATH` and `VK_INSTANCE_LAYERS`. Export a recipe in the same mode as the intended replay. Both routes load the same DLL and require the fixture's application name. No system layer installation or registry changes are necessary. The undo stack holds actual resources for the lifetime of each renderer. It is unwound before the child exits.
