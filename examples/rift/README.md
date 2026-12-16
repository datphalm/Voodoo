# Rift in a browser

Split one city between night and day, fly up the river and look straight up. The river overhead is the other side of the same mesh.

## Build a single offline page

From the checkout root with Go 1.27 and Python 3.10+ run

```sh
python -B examples/rift/build.py Try-Rift.html
```

Choose an unused output path. Open the **built file** in a browser with WebGL 2, WebAssembly and `DecompressionStream`, such as a recent Chrome or Edge. The page starts in Vietnamese. Choose **English** in the top right to switch. [index.html](index.html) is the source template.

## Try the two branches

1. Select **Merge**. You start on `fusion`, a fork of the flat night scene. The other branch, `orbit`, bends the daytime city by 360°. The result keeps the bend and the night palette. The revision numbers come from [Voodoo’s Go branch engine](../../internal/branch/branch.go).
2. Select **Compare**. Drag the divider or use the left and right arrow keys to move night across the city. The left side is the active branch. The right side reads the source tip with `DAG.Snapshot`. Moving the divider changes neither branch.
3. Choose **Fly the river**, then **Look up**. Flight is available for the city at +360° on every visible side. Reduced motion keeps the camera still and changes the view instantly. Choose **Exit river** to orbit by dragging and zoom by scrolling.
4. Select **Rewind**. The active branch returns to the flat night scene. Select `opposite` under **Editing** and `orbit` as **Source**. Click **Merge**. The two branches changed the same angle to −180° and +360°. A conflict keeps the current value.
5. Fork your own branch, drag the slider and switch the lights. Each slider gesture previews the geometry and saves one revision on release. **Start over** resets history, keeping the selected model. Reload the page to reset everything.

## Bring a model

Expand **Import a model or export the result** and select **Open OBJ**. Try [Folded Bird](Folded-Bird.obj) after the first merge. Switch the source or check out another branch to see how the same changes affect the new geometry. Choose **City** to return to the original.

- Use a local, Y-up OBJ with faces, nonzero width along X and extent along Y or Z. Limits are 8 MiB, 120,000 positions, 120,000 triangles, 64 corners per face, 4,096 material names and 16,384 characters per line. Reference vertices after they are defined. Positive and relative negative indices work.
- The [importer](mesh.js) triangulates faces as a fan. Triangulate concave faces before exporting your OBJ. It centers, scales and repeats the model up to 18 times, with a combined limit of 180,000 triangles. The model is shared across branches. Only the angle and palette toggle are versioned.
- The [city generator](../drivers/blender/city.py) defines the day and night swatches. The importer assigns these to `usemtl` groups in order, or by height when no group is present. It ignores texture coordinates and normals and opens no external resources, including MTL files.
- **Save PLY** exports the active branch, even in comparison mode. The binary little-endian PLY contains Z-up triangles with the bend applied and RGB colors per vertex. Each triangle has its own vertices. Cameras, shaders, lights, modifiers and branch history stay out of the export. In Blender, import the PLY with sRGB colors. To see them in Solid mode, choose **Attribute** for the viewport color.

## What runs locally

The build embeds the triangulated city, the [WebGL renderer](city.js), a [Go adapter](main_js.go), Go’s WebAssembly runtime and license, and the project license. The page performs no network requests and needs no server, desktop connection or persistent storage. The [Blender driver](../drivers/blender/) is a separate demo that reads and writes actual Blender object properties using the same branch implementation.
