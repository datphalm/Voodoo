<div align="center">

<picture>
  <source media="(prefers-color-scheme: dark)" srcset="docs/assets/voodoo-logo-dark.svg" />
  <source media="(prefers-color-scheme: light)" srcset="docs/assets/voodoo-logo-light.svg" />
  <img src="docs/assets/voodoo-logo-light.svg" alt="voodoo" width="340" />
</picture>

<br />

**Edit live apps. Undo by ID.**

Change a browser page, wire events between apps or record an edit as a reusable mod. Run it from a Go binary or a coding agent over MCP.

[Get started](#get-started) · [Local drivers](#local-drivers) · [Four demos](#four-demos) · [MCP recipes](docs/MCP_RECIPES.md) · [Benchmarks](benchmarks/RESULTS.md)

</div>

## Get started

**From this checkout** with Go 1.27, install the CLI on macOS, Linux or Windows. Make sure your Go binary directory is on PATH.

```sh
go install ./cmd/voodoo
voodoo doctor
```

**One-line installers** work once the latest [GitHub release](https://github.com/datphalm/Voodoo/releases) includes both scripts, archives and `SHA256SUMS`. Until then, use the checkout above. Review the linked scripts before running them. The [packaging code](packaging/README.md) checks release digests and installs the CLI and eight Go driver executables. Build the Windows test programs separately for the local driver examples below.

[macOS](scripts/install.sh) on Intel or Apple silicon and [Linux](scripts/install.sh) on x64

```sh
curl -fsSL https://github.com/datphalm/Voodoo/releases/latest/download/install.sh | sh
```

Add `$HOME/.local/bin` to PATH if needed.

[Windows](scripts/install.ps1) on x64, in PowerShell

```powershell
& ([scriptblock]::Create((Invoke-RestMethod https://github.com/datphalm/Voodoo/releases/latest/download/install.ps1)))
```

**Try a package without attaching to anything.** In a writable directory with no existing `pulse` folder, run the same commands on all three platforms.

```sh
voodoo doctor --json
voodoo init pulse
voodoo verify pulse
```

Inspect `pulse/mod.js`, `pulse/mod.toml` and `pulse/voodoo.lock`. Change one byte in the script and verify again. The lock check catches the edit. A matching lock is only as trustworthy as its source.

The CLI, including package tools and the MCP server, builds for all four targets with `CGO_ENABLED=0` and [one external Go module](go.mod). The original four drivers are `android`, `audio`, `fsclip` and `sysmon`. Live features depend on permissions and OS adapters. Window Portal uses Windows DWM, and audio needs Windows WASAPI. Android integration requires ADB and an authorized device.

## Local drivers

Try a reversible change on a test program you build yourself. The four additional Go drivers build on all four release targets. These [11 recipes](examples/drivers/recipes/) require **Windows x64** and the corresponding local fixture files. The drivers start their own children. Each provider supports one connection at a time per workspace.

| Provider | Try it | What changes |
| --- | --- | --- |
| [gfx](drivers/gfx/README.md) | `gfx-dx11`, `gfx-dx12`, `gfx-opengl`, `gfx-vulkan` | Replace a fragment or pixel shader and read the rendered pixel. DirectX 12 uses WARP and retains the original pipeline state object for undo. |
| [vm](drivers/vm/README.md) | `vm-jvm`, `vm-python`, `vm-dotnet`, `vm-unreal`, `vm-unity` | Change a score. The VDP API also supports atomic batches and field watches. Unreal and Unity are reduced C++ layout tests only. |
| [net](drivers/net/README.md) | `net` | Install a reversible JSON rule for the fixture's pinned TLS echo service on `127.0.0.1`. Exercise HTTP/1.1, HTTP/2 and WebSockets through VDP. |
| [native](drivers/native/README.md) | `native` | Update the score in a self-built fixture. The [MCP example](docs/MCP_RECIPES.md#inspect-the-native-fixture) works with its four declared fields. |

### Replay a shader

On Windows x64, start PowerShell in the checkout with Go 1.27, MSYS2 UCRT64 at `C:\msys64\ucrt64`, the Windows DirectX 12 runtime, WARP and `d3dcompiler_47.dll`. This example uses a separate offscreen renderer and needs no running app.

```powershell
& ./drivers/gfx/build.ps1 -Backend dx12
go run -mod=readonly ./examples/drivers/demo -replay gfx dx12
```

Expect a red baseline `[255,0,0,255]`, green after apply `[0,255,0,255]`, then red after rollback. The demo closes its driver. Use `-export` in place of `-replay` to print the manifest. The saved rule replays locally without a model request.

### Keep a change live

After the build above, use a fresh disposable session. Set `VOODOO_DRIVER_DIR` before the sidecar starts, since an existing sidecar retains its original environment. Use a directory you trust. Each provider directory must contain its driver executable and matching `testdata/fixture` files.

```powershell
go build -o voodoo.exe ./cmd/voodoo
$env:VOODOO_DRIVER_DIR = (Resolve-Path ./drivers).Path
./voodoo.exe doctor --json
$recipe = './examples/drivers/recipes/gfx-dx12/mod.toml'
./voodoo.exe apply $recipe local --dry-run
$edit = ./voodoo.exe apply $recipe local --json | ConvertFrom-Json
if (-not $edit.handle) { throw 'No local undo handle returned' }
try {
    ./voodoo.exe graph read gfx/pipeline pixel --json
    ./voodoo.exe top --once
} finally {
    ./voodoo.exe undo $edit.handle
}
```

To inspect the running fixture interactively, run the commands through the handle check, then run `./voodoo.exe studio start` and select the local workspace. The graph shows provider state and the event stream shows redacted notifications. Use **either** Studio's per-mod undo **or** the returned handle. A successful undo closes that provider and invalidates its handle. Direct graph writes to a recipe-owned provider are blocked. Run `./voodoo.exe studio stop` when finished.

### Build the full fixture bundle

Check each driver's requirements in the table above. The VM tests use JDK 17, CPython 3.14 and CoreCLR 8 or 10. The full set also needs OpenSSL 3, Vulkan with `glslc` and OpenGL 3.3. To use a separate directory with an installed CLI, run [stage-driver-fixtures.ps1](scripts/stage-driver-fixtures.ps1) from the checkout. Choose a new directory under an existing parent and set the variable before starting a new session.

```powershell
$bundle = Join-Path $env:LOCALAPPDATA 'voodoo-driver-bundle'
& ./scripts/stage-driver-fixtures.ps1 -OutDir $bundle
$env:VOODOO_DRIVER_DIR = $bundle
voodoo doctor --json
```

For a developer check, install the [five SDK toolchains](docs/VDP_V1_SPEC.md#try-a-driver) and run `& ./scripts/verify-drivers.ps1 -RaceChildren`. It rebuilds the checkout fixtures, runs conformance tests and checks export and fresh replay. See [VDP launch and rollback](docs/VDP_V1_SPEC.md#launch-a-separately-built-target) for supported target types and pinning.

For a longer Windows x64 check, close any fixtures running from this checkout and run `& ./scripts/verify-reliability.ps1`. It runs 100 apply and undo cycles per recipe on a shared host, exercises 640 extra loopback TLS connections, interrupts private test processes during apply and rollback, and fuzzes 12 parsers and transforms. Use `-Suite soak`, `-Suite pressure`, `-Suite fault` or `-Suite fuzz` to repeat one group. The suite requires local toolchains and a populated Go module cache. It checks for leftover processes and rejects skipped cases.

## Four demos

Run the [launchers](scripts/demos/) from a checkout on Windows with PowerShell 5.1 or later. They use `voodoo.exe` in the repository root or build it with Go 1.27. Use disposable sessions on systems you have permission to modify.

### 1. Rewind Chrome from Notepad

<!-- Showcase 1
<p align="center">
  <img src="https://github.com/user-attachments/assets/0d861b3d-eeaa-4756-936e-0307ce72291b" alt="Chrome runner rewinding after a crash while Notepad supplies commands" width="820" />
</p>
-->

Start the [runner adapter](mods/dino-multiverse/) with Chrome and Notepad installed. Press **Space** in Chrome. Type `night` in the new Notepad document and press Enter. After a crash, press **R** in Chrome to try the jump again.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-dino.ps1 -ChromeDino
```

To detach the mod, run `.\voodoo.exe undo --mod dino-multiverse --app chrome --isolated`.

### 2. Dock a live window

<!-- Showcase 2
<p align="center">
  <img src="https://github.com/user-attachments/assets/bca43b50-0865-4998-947f-d349219ec83d" alt="A DWM thumbnail docked inside Windows Terminal" width="820" />
</p>
-->

[Window Portal](mods/window-portal/) tracks a live thumbnail as its host moves. The launcher creates two demo windows and detaches the thumbnail at the end.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1
```

### 3. Switch WebGL passes

<!-- Showcase 3
<p align="center">
  <img src="https://github.com/user-attachments/assets/461486b4-0225-4d34-8a9b-1498a79cb950" alt="A 3D scene switching between X-ray, CRT and wireframe passes" width="820" />
</p>
-->

Open the [local shader scene](mods/canvas-xray-shader/) in an isolated Chrome profile. Press **1** for X-ray, **2** for CRT, **3** for wireframe or **0** for the original view.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1
```

Run `.\voodoo.exe undo --mod canvas-xray-shader --app chrome --isolated` to remove the mod.

### 4. Pair in VS Code without extensions

<!-- Showcase 4
<p align="center">
  <img src="https://github.com/user-attachments/assets/392946a2-ffd2-4933-9dfa-aeccf1be986a" alt="Two VS Code windows sharing text and peer cursors" width="820" />
</p>
-->

Use a standard Windows installation of VS Code desktop. The [co-op launcher](scripts/demos/demo-vscode-coop.ps1) opens two isolated workbenches with extensions disabled. Type in either [shared scratchpad](mods/vscode-live-coop/) to send edits and cursors through a local `voodoo relay` room.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1
```

The scratchpads are temporary and separate from your project files. Copy any text you need before the two-minute timer expires. Press **Ctrl+C** in the launcher to start cleanup early. It calls targeted undo in each session.

## From a trace to a rule

A Causal Trace can carry a replay hint for an action. Try this [sample trace](site/trace.json) from the repository root with a fresh output directory.

```sh
voodoo wish compile --from-trace site/trace.json --event 1 --out replay-mod
voodoo verify replay-mod
```

Read `replay-mod/mod.toml`. Its rule publishes `demo.ready` on apply. Local replay makes no model calls, so it costs **0 model tokens**. Prompts you use to design or inspect the rule still consume tokens.

`voodoo verify` checks a package offline. **`voodoo wish verify` executes the action** and a sent event cannot be recalled. See the [record and replay example](docs/MCP_RECIPES.md#record-one-local-event-and-replay-it) before running a live check.

## Connect a coding agent

For clients that use `mcpServers`, merge this entry into your configuration. Set `command` to the absolute binary path if the client cannot find `voodoo` on PATH.

```json
{
  "mcpServers": {
    "voodoo": { "command": "voodoo", "args": ["mcp"] }
  }
}
```

Try asking the agent to call `doctor_report` for session diagnostics. See the [30 tools](mcp.json) and [MCP recipes](docs/MCP_RECIPES.md) for more examples and the Codex TOML configuration.

## What undo can restore

A mod ID scopes undo to one mod. Bare `voodoo undo` attempts cleanup across sessions. After an interruption, `voodoo undo --recover` also checks the write-ahead log and tries pending receipts in reverse order. CRC32 detects corruption and HMAC authenticates record contents with a local key.

Restoration can fail if a target disappears or another writer changes its state. Check the recovery report. External effects such as delivered messages can survive undo. Review the [rollback limits](DISCLAIMER.md) and [trust boundaries](SECURITY.md) before working with real data.

## Explore the repository

- [Example mods](mods/) and [demo scripts](scripts/demos/)
- [VDP v1 wire protocol](docs/VDP_V1_SPEC.md) and [driver SDKs](sdk/vdp/) for Go, TypeScript, Python, Rust and C++ with no external SDK dependencies
- [Three-run benchmark medians](benchmarks/RESULTS.md) and [the interactive site](site/)
- [Changelog](CHANGELOG.md) and [CI checks](.github/workflows/ci.yml)
