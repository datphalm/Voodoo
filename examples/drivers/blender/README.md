# Rift · Fork a mesh while Blender is open

One branch curves a city into a ring. Another switches 22 material colors to night. The third keeps both. You can take apart the result in the same window.

[Watch the Blender capture](../../../docs/media/rift.webp) · [Launcher](../../../scripts/demos/rift.py) · [Go merge engine](../../../internal/branch/branch.go) · [Browser experiment](../../rift/)

## Start with a city

Use Blender 4.5 LTS, Python 3.10 or later and Go 1.27. The launcher uses the Python standard library and the VDP SDK in this checkout. The first build may download Go dependencies. From the repository root, run

```sh
python -B scripts/demos/rift.py
```

Use `python3` if needed. On Windows the launcher checks PATH and the default Blender 4.5 installation. Point it to a portable copy with `--blender "C:\path to Blender\blender.exe"`. The sample was tested on Windows x64 with Blender 4.5.18 LTS.

Wait for the `rift / fusion >` prompt. Enter these commands one at a time and look at Blender after each one.

```text
checkout orbit
checkout night
checkout fusion
diff night fusion
```

The first view has the curved street layout, the second has the night colors and the third has both. The diff shows a bend angle in radians. The demo creates a 73,920-vertex mesh, and the Bend modifier leaves the original vertices in place. The colors are for Blender’s solid viewport with material colors enabled. You can orbit the result with the middle mouse button.

Now make two branches disagree on the same angle.

```text
checkout main
fork reverse
bend -180
merge orbit
read
```

The merge should report a conflict. The active object should still have a bend of −180°. The `bend` command accepts degrees from −720 to +720. `read` returns Blender's stored angle in radians. Try `checkout fusion` to revisit the combined edit. For a blank start with the flat city, pass `--manual` and create your own branches using `fork NAME`, `bend DEGREES`, `night` and `day`.

## Try a mesh that has never heard of Rift

```sh
python -B scripts/demos/rift.py --selection
```

This opens a **new factory window**. Leave the default cube selected for this exercise. Press Enter in the terminal to bind it. The launcher skips the city generator and does not run a preset animation in this mode.

1. Enter `fork top`. In Blender press Tab for Edit Mode, move **one** vertex and press Tab again to return to Object Mode. For a repeatable example you can instead enter `vertex 0 1.5 1 2` at the prompt.
2. Enter `checkout main` to get the original cube back. Run `diff main top` to see which point moved.
3. Enter `fork bottom`. Move a different vertex in Blender and return to Object Mode, or enter `vertex 6 -2 -1 1.5` if you used vertex 0 above.
4. Enter `fork sculpt` then `merge top`. Both corners now belong to the same cube. The original two branches remain available.
5. Enter `checkout main`, `fork other`, change the first corner to a third position and enter `merge top`. The conflict leaves your latest edit in place.

For another model, create or import a local mesh in the new scene **before** pressing Enter. Avoid opening a different .blend file in this session because it replaces Blender’s event handlers. Select a mesh in Object Mode with XYZ Euler rotation. You can edit in Blender between commands. Return to Object Mode before asking the driver to read or write. Run `checkpoint` to record the latest values for `diff`, or switch to another branch to capture the branch you are leaving. Use `rewind` for one step within the current branch.

## What gets versioned

| Cell | Meaning | Scope |
| --- | --- | --- |
| `location`, `rotation`, `scale` | Local Blender transforms | One 3-vector per cell |
| `vertex_N` | Position of a point in local space | One cell per vertex on single-user meshes of up to 32 vertices without shape keys |
| `bend` | Angle of the first Simple Deform modifier in Bend mode | One scalar, if present |
| `materials` | RGBA viewport colors | One palette cell for up to 64 local, unshared materials |
| `geometry` | SHA-256 of base and evaluated positions, vertex and polygon counts | Read-only evidence |

Two different edits to the same **cell** can conflict, including two different channels of one color. Topology, node graphs, files, the rest of the scene and external effects remain outside the history. Keep the bound object, topology and material ownership stable. The driver checks the indexed connectivity of small meshes before applying a vertex edit. For playback on a larger mesh, the modifier takes care of the geometry. The driver does not store hundreds of thousands of vertex coordinates in each revision.

The [launcher](../../../scripts/demos/rift.py) starts a private Voodoo Sidecar and the [driver](driver.py) opens Blender with factory settings, offline mode and automatic file scripts disabled. A private pipe carries JSON to a [main-thread timer](live.py). The driver exposes query, read, write and rollback. The [session](../../../internal/session/history.go) manages selected VDP cells. The [Go engine](../../../internal/branch/branch.go) handles common ancestors and merge conflicts. [Read-back verification](../../../internal/diff/cells.go) checks the restored properties.

Enter `quit` in the terminal **before** closing the window. The driver tries to unwind outstanding writes while preserving newer observed edits from Blender. Keep work you want by saving a separate copy first. History is local to this session. The launcher prints a separate temporary recovery directory for this Blender window. Blender may leave a recovery file there after you close the window. No add-on is installed and no existing process is targeted.

## Verify headlessly

```sh
python -B scripts/demos/rift.py --check --report rift-check.json
```

Use a new path for the optional report. The check opens two fresh background sessions, one for the sample and one for Blender's factory cube. It compares the properties read back from Blender, checks that a successful merge has two parents, tests stale writes and conflicting edits, then verifies checkout against the starting state. The city test revisits both ±720° endpoints after Blender has stored them at single precision. On the cube it also compares the four hashes of the original, two independent vertex edits and the merged geometry. No GPU or desktop capture is needed for the check.
