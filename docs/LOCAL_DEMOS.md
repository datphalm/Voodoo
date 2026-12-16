# Local driver recipes and Windows demos

## Local drivers

Try a reversible change on a test program you build yourself. The four additional Go drivers build on all four release targets. These [11 recipes](../examples/drivers/recipes/) require **Windows x64** and the corresponding local fixture files. The drivers start their own children. Each provider supports one connection at a time per workspace.

| Provider | Try it | What changes |
| --- | --- | --- |
| [gfx](../drivers/gfx/README.md) | `gfx-dx11`, `gfx-dx12`, `gfx-opengl`, `gfx-vulkan` | Replace a fragment or pixel shader and read the rendered pixel. DirectX 12 uses WARP and retains the original pipeline state object for undo. |
| [vm](../drivers/vm/README.md) | `vm-jvm`, `vm-python`, `vm-dotnet`, `vm-unreal`, `vm-unity` | Change a score. The VDP API also supports atomic batches and field watches. Unreal and Unity are reduced C++ layout tests only. |
| [net](../drivers/net/README.md) | `net` | Install a reversible JSON rule for the fixture's pinned TLS echo service on `127.0.0.1`. Exercise HTTP/1.1, HTTP/2 and WebSockets through VDP. |
| [native](../drivers/native/README.md) | `native` | Update the score in a self-built fixture. The [MCP example](MCP_RECIPES.md#inspect-the-native-fixture) works with its four declared fields. |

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

Check each driver's requirements in the table above. The VM tests use JDK 17, CPython 3.14 and CoreCLR 8 or 10. The full set also needs OpenSSL 3, Vulkan with `glslc` and OpenGL 3.3. To use a separate directory with an installed CLI, run [stage-driver-fixtures.ps1](../scripts/stage-driver-fixtures.ps1) from the checkout. Choose a new directory under an existing parent and set the variable before starting a new session.

```powershell
$bundle = Join-Path $env:LOCALAPPDATA 'voodoo-driver-bundle'
& ./scripts/stage-driver-fixtures.ps1 -OutDir $bundle
$env:VOODOO_DRIVER_DIR = $bundle
voodoo doctor --json
```

For a developer check, install the [five SDK toolchains](VDP_V1_SPEC.md#try-a-driver) and run `& ./scripts/verify-drivers.ps1 -RaceChildren`. It rebuilds the checkout fixtures, runs conformance tests and checks export and fresh replay. See [VDP launch and rollback](VDP_V1_SPEC.md#launch-a-separately-built-target) for supported target types and pinning.

For a longer Windows x64 check, close any fixtures running from this checkout and run `& ./scripts/verify-reliability.ps1`. It runs 100 apply and undo cycles per recipe on a shared host, exercises 640 extra loopback TLS connections, interrupts private test processes during apply and rollback, and fuzzes 12 parsers and transforms. Use `-Suite soak`, `-Suite pressure`, `-Suite fault` or `-Suite fuzz` to repeat one group. The suite requires local toolchains and a populated Go module cache. It checks for leftover processes and rejects skipped cases.

## Rift

Fork one mesh in a fresh Blender process. The launcher requires Blender 4.5 LTS, Go 1.27 and Python 3.10+. Use `python3` where appropriate. The first Go build may download the module in [go.mod](../go.mod). From the checkout root run

```sh
python -B scripts/demos/rift.py
```

The first branch changes Blender’s Bend modifier. The second changes the viewport colors of 22 materials. The demo forks `fusion` from `night`, then runs `voodoo branch merge orbit`. Check the angle in the Modifiers panel. Orbit the scene with the middle mouse button. The driver uses Blender’s Python API in a fresh factory session with automatic file scripts disabled.

Try `checkout main`, `fork reverse`, `bend -180` and `merge orbit` at the Rift prompt. The two branches disagree on the same property. Check that the angle stays at −180°. Use `checkout fusion` to return to the ring. Enter `quit` to detach and restore outstanding driver edits. Close the Blender window yourself. Save a copy first to keep an edited scene. Blender’s own saves and recovery data can persist.

For a browser-only experiment, run `python -B examples/rift/build.py Try-Rift.html` with a new output path. Open the generated file in Chrome or Edge. Choose **English**, **Merge**, **Compare** and **Fly the river**. Drag the divider to see both branches or choose **Look up**. You can also import an OBJ and export the active branch as a PLY.

[Path options, manual edits, tracked properties and headless verification](../examples/drivers/blender/) · [Browser controls and file limits](../examples/rift/) · [Recording](media/README.md#rift)

## Gravity

Click a photo in Chrome and catch it as editable text in VS Code. Sign it, save and listen. The signature and the picture are both in the sound. [Try the audio step offline](gravity.html) by opening <code>docs/gravity.html</code> in a browser, or use the Windows launcher for the full interaction.

### Run with two real windows

Use a standard Windows installation of Chrome and non-portable VS Code, Go 1.27 and Python 3.10+. From the checkout root run

```powershell
python -B scripts/demos/gravity.py
```

1. Wait for the prompt. Leave the blank <code>Gravity.txt</code> tab selected in the new VS Code window. Click the photo in the new Chrome window or focus it and press Enter. Move VS Code on the primary display while the letters travel.
2. Click the editor and press Ctrl+Home. Type a short signature on the empty first line and press Ctrl+S. Try <code>VOODOO</code>, then change it to <code>HELLO</code> and save again. Use up to 12 letters A–Z, digits, spaces, periods, hyphens, question marks or exclamation marks.
3. Each changed, valid save creates another WAV in the directory printed by the launcher. The remaining 36 lines are an editable 84-column score. Use space and <code>.:-=+*#%@</code> from quiet to loud. Replace a few characters with spaces to cut a hole in the picture. Each column lasts 50 ms.
4. Click Chrome to replay. Escape restores the photo. Press Enter in the terminal to remove the mod and close the temporary windows. Save your text first. The demo also ends after three minutes. Copy the outputs out of the temporary directory if you want to keep them.

The [launcher](../scripts/demos/gravity.py) uses isolated profiles and a new scratch directory. It starts the local build, serves only the selected image, the locked spectrum module and the current WAV on loopback, and applies [Gravity](../mods/gravity/mod.js) to the two selected windows. Only use trusted, non-sensitive pictures. Other local processes may be able to read the loopback resources. No VS Code extension or cloud service is required.

The first sample run downloads and verifies one JPEG from NASA. To cache both images ahead of time, run the first two commands below while online. Use the third after that, or supply a local JPEG or PNG up to 12 MiB. The <code>--offline</code> flag skips sample downloads. The Go build needs its dependencies cached if you disconnect.

```powershell
python -B scripts/demos/gravity.py --prepare
python -B scripts/demos/gravity.py --prepare --sample earth
python -B scripts/demos/gravity.py --sample earth --offline
python -B scripts/demos/gravity.py --image ".\my-photo.jpg"
```

The launcher respects reduced motion. Pass <code>--motion</code> to opt into the transition. Keep both windows on the primary display at their initial zoom. The animation can be misaligned if you resize a window or move it to another display. The text and WAV stay the same.

### Check the sound independently

Use any platform with Python 3.10+ and FFmpeg. The first command turns the [saved text](../examples/gravity/moon.txt) into the same audio format without opening desktop applications. The second reads only the WAV. It draws frequencies up to 2 kHz. You can substitute a WAV produced by the Windows demo or the browser.

```sh
python -B scripts/demos/gravity_audio.py examples/gravity/moon.txt moon.wav
ffmpeg -i moon.wav -lavfi "showspectrumpic=s=264x256:legend=0:scale=lin:color=intensity:gain=2.9:win_func=hann,crop=264:128:0:128,scale=660:880:flags=lanczos" -frames:v 1 moon.png
```

Chrome samples the image at 84 × 36. The launcher passes four bounded brightness strings to the workbench through revision-checked Voodoo graph writes. The workbench mod translates those values into text and returns the grid and its destination through the graph. A temporary click-through Windows layer draws the transition. The launcher writes the grid to the empty scratch file so VS Code can reload it. On save, Python turns each column into a chord and writes 8 kHz, 16-bit mono PCM. Chrome reads only the audio to produce the [spectrogram](../mods/gravity/spectrum.js). The result is a low-resolution interpretation of the photo. There is no embedded JPEG or recording of sound in space.

The Moon and Earth examples come from [NASA/JPL, Clementine PIA00302](https://images.nasa.gov/details/PIA00302) and [NASA/JSC, Apollo 17 AS17-148-22727](https://images.nasa.gov/details/as17-148-22727).

## Scene Director

Use Windows, Python 3.10+, Go 1.27 and a standard installation of Chrome with WebGL 2. Start in the checkout root. The [launcher](../scripts/demos/scene_director.py) builds this checkout and uses its own temporary Voodoo and Chrome profiles.

```powershell
python -B scripts/demos/scene_director.py --notepad
```

Leave the new `Voodoo-….txt` document selected. Type `wire`, then `dust` and `heart` on separate lines. Drag the scene to orbit. Now replace **all** the text in this document with the block below.

```text
draw
.......
.#...#.
.#...#.
.......
..###..
.#...#.
#.....#
```

Swap the fifth and seventh rows of the picture. The mouth flips. Each `#` is a lit cell and each `.` is empty. Try a different shape with at least one lit cell or use **draw** on the [offline demo page](index.html#try-scene-director) to make a pattern. Replace the whole document with `voodoo` for the project mark or `home` to restore the original view.

**No editor required.** Omit `--notepad` to use only the keyboard. In Chrome, use **1** for wireframe, **2** for the point cloud, **3** for the heart, **4** for the logo or **0** to return to the city. The drawing mode needs the document. Reduced motion disables the particle transitions and pulsing.

**What is running.** The [Three.js r187 keyframes example](https://github.com/mrdoob/three.js/blob/r187/examples/webgl_animation_keyframes.html) loads unchanged from a loopback server. On the first run the launcher downloads about 7 MB of [pinned files](../scripts/demos/three-r187.json) from the upstream repository, including the license. Only files matching their SHA-256 digests are served. Use `--prepare` to populate the cache in advance, `--cache DIR` to select a folder or `--offline` to disallow Three.js downloads. Offline builds also need Go and the Go module cache. [Model credit and modifications](media/README.md#credits).

The [mod](../mods/scene-director/mod.js) hooks the existing scene's render callback. Its [particle module and GPU shaders](../mods/scene-director/particles.js) load from a separate local path checked against the mod lock. The mod samples the current model once when you enter particle mode and uses that snapshot until you return home. This mod targets the r187 example specifically. Different scene layouts need their own adapter. The source files on disk stay unchanged.

**Scope and cleanup.** The opt-in editor bridge uses Windows UI Automation on one edit control. The local provider can read this control's text. Only five recognized words or a complete 49-cell pattern reach the mod through `scene.command`. Use only the new scratch document and keep private text out of it. The launcher checks the selected tab and stops on a switch. It never saves or closes your Notepad window. Close the scratch document yourself when finished. The temporary text file is in your system temp directory.

Press Enter in the terminal to remove this mod, see the restored scene for three seconds and close the demo tab. The launcher stops its own Sidecar. It times out after three minutes unless you set `--seconds 60` or another duration from 1 to 3600. Avoid using the isolated Chrome profile for other work. If the launcher cannot identify one editor, switch to keyboard mode.

## Four demos

[Watch the four original recordings](media/README.md#what-you-see).

Run the [launchers](../scripts/demos/) from a checkout on Windows with PowerShell 5.1 or later. They use `voodoo.exe` in the repository root or build it with Go 1.27. Use disposable sessions on systems you have permission to modify.

### 1. Control Chrome from Notepad

Start the [runner adapter](../mods/dino-multiverse/) with Chrome and Notepad installed. Press **Space** in Chrome. Type `night` in the new Notepad document and press Enter. After a crash, press **R** in Chrome to try the jump again.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-dino.ps1 -ChromeDino
```

To detach the mod, run `.\voodoo.exe undo --mod dino-multiverse --app chrome --isolated`.

### 2. Dock a live window

[Window Portal](../mods/window-portal/) tracks a live thumbnail as its host moves. The launcher creates two demo windows and detaches the thumbnail at the end.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-window-portal.ps1
```

To use your own windows, choose the source and host in the local picker.

```powershell
powershell -STA -NoProfile -File .\scripts\demos\demo-window-portal.ps1 -Pick -Seconds 120
```

The picker lists visible, titled windows in the current session. It excludes the launcher process. Open both windows before launching, or click **Refresh**. Choose a source you can safely show on screen and a different host. Press **Esc** to cancel or **Start preview** to dock the thumbnail. The launcher uses 15 seconds by default. Use `-Seconds` for 1 to 3600 seconds or press **Ctrl+C** in the launcher to stop early. If the overlay slot is in use, end the previous session first. You can still supply both `-Source` and `-Target` handles instead of `-Pick`.

### 3. Switch WebGL passes

Open the [local shader scene](../mods/canvas-xray-shader/) in an isolated Chrome profile. Press **1** for X-ray, **2** for CRT, **3** for wireframe or **0** for the original view.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-shader-xray.ps1
```

Run `.\voodoo.exe undo --mod canvas-xray-shader --app chrome --isolated` to remove the mod.

### 4. Pair in VS Code without extensions

Use a standard Windows installation of VS Code desktop. The [co-op launcher](../scripts/demos/demo-vscode-coop.ps1) opens two isolated workbenches with extensions disabled. Type in either [shared scratchpad](../mods/vscode-live-coop/) to send edits and cursors through a local `voodoo relay` room.

```powershell
powershell -NoProfile -File .\scripts\demos\demo-vscode-coop.ps1
```

The scratchpads are temporary and separate from your project files. Copy any text you need before the two-minute timer expires. Press **Ctrl+C** in the launcher to start cleanup early. It calls targeted undo in each session.

## Video Shelf

Use [the same four recordings](media/clips/) to test [this Chrome mod](../mods/video-shelf/mod.js) in a stock Python directory listing. The [21-second walkthrough](media/shelf.mp4) is also available [in Vietnamese](media/shelf-vi.mp4). The instructions below use the checkout root, Chrome, Go 1.27 and Python 3.10+. Use `python` instead of `python3` on Windows. Use a fresh Voodoo session and keep other isolated Chrome mods closed during this example.

**1. Start the server.** Only the bundled clips need to be served. Check the command started successfully before continuing. If port 8000 is in use, choose another free port in all three places.

```sh
python3 -m http.server 8000 --bind 127.0.0.1 --directory docs/media/clips
```

**2. Open the directory.** From a second terminal in the same checkout, open an isolated Chrome tab and wait for the text links to appear.

```sh
go run ./cmd/voodoo attach chrome --isolated --url http://127.0.0.1:8000/
```

**3. Apply the reviewed mod.** The package requests the DOM capability. The CLI checks its lock before changing the tab. Start the first clip and then the next. Only one should keep playing.

```sh
go run ./cmd/voodoo apply mods/video-shelf chrome --isolated --tab http://127.0.0.1:8000/ --lock
```

**4. Return to the links.** Keep the tab open until you see the list again.

```sh
go run ./cmd/voodoo undo --mod video-shelf --app chrome --isolated
```

Check the first terminal. There should be one request for the root document and separate requests for the media. Chrome may also request a favicon. Close the isolated window. End the server with Ctrl+C. If this was your only session, you can stop the background service with `go run ./cmd/voodoo sidecar stop`. As with other isolated sessions, Chrome may keep profile and cache data.

The mod recognizes Python's default English root listing on `http://127.0.0.1`. It accepts 1–12 direct MP4 links whose filenames start with an ASCII letter or digit and contain only ASCII letters, digits, dots, hyphens and underscores. It leaves the links in the document, hides the list while mounted, and pauses and releases its players on cleanup. Use a folder of public clips you control. Python's development server can follow symlinks, and other local processes can read the served files.

## From a trace to a rule

A Causal Trace can carry a replay hint for an action. Try this [sample trace](trace.json) from the repository root with a fresh output directory.

```sh
voodoo wish compile --from-trace docs/trace.json --event 1 --out replay-mod
voodoo verify replay-mod
```

Read `replay-mod/mod.toml`. Its rule publishes `demo.ready` on apply. Local replay makes no model calls.

`voodoo verify` checks a package offline. **`voodoo wish verify` executes the action** and a sent event cannot be recalled. See the [record and replay example](MCP_RECIPES.md#record-one-local-event-and-replay-it) before running a live check.

## Frame alert

With Go 1.27 in the checkout, send the same event before installing the rule, while it is active and after undo. No app or sidecar starts. The default 24 ms sample triggers a single alert at the 16 ms threshold.

```sh
go run ./cmd/voodoo demo
go run ./cmd/voodoo demo --sample 12 --budget 16 --json
go run ./cmd/voodoo demo --budget 20 --out frame-budget
go run ./cmd/voodoo verify frame-budget
```

The second run stays quiet. The third writes a manifest and lockfile to a new folder. Sample and budget accept whole milliseconds from 1 to 64. The [rule builder](../site/README.md) previews the same predicate. A shared link carries those two numbers. An offline copy uses the command instead of your filesystem path.
