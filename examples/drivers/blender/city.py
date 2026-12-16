"""An original city for Blender's ordinary Bend modifier and material slots.

The driver is independent of this sample. No keyframes, handlers or scripts
are embedded in the mesh. Each box, window and road has real vertices.
"""

import math
from random import Random

# Material names and sRGB swatches in the same order as the Blender slots.
SWATCHES = (
    ("Underpass", "23384b", "080b1e"),
    ("Steel", "52708c", "182148"),
    ("Road", "354358", "0c132c"),
    ("Plaza", "adb9bd", "243451"),
    ("Water", "148ba4", "092c51"),
    ("Foam", "79e7f2", "21dfff"),
    ("Ivory", "faf3dc", "65578a"),
    ("Cloud", "dce4ee", "2e426b"),
    ("Concrete", "a6bcd3", "20264d"),
    ("Glass", "6ca0bb", "101833"),
    ("Shadow", "355979", "0c1028"),
    ("Park", "45aa8e", "0b5258"),
    ("Grove", "94d28b", "12958a"),
    ("Amber", "ff7531", "ff6630"),
    ("Rail", "ffc244", "ffbe43"),
    ("Cabin", "fef4d5", "fff4b5"),
    ("Horizon", "d1ebf7", "49f4ff"),
    ("Sign", "f85e49", "fc388d"),
    ("Twilight", "6983a1", "7455fe"),
    ("Ice", "66dbef", "009ef3"),
    ("Balcony", "2f5972", "141d3d"),
    ("Lamp", "f1fcff", "fffbe9"),
)


def palette(night=False):
    def linear(n):
        f = n / 255
        return f / 12.92 if f <= 0.04045 else ((f + 0.055) / 1.055) ** 2.4

    return [
        [linear(channel) for channel in bytes.fromhex(row[2 if night else 1])] + [1.0] for row in SWATCHES
    ]


def geometry(seed=42):
    """Use local X for the road, Y for height and Z for depth. Bend about Z."""
    rng = Random(seed)
    verts, faces, colors = [], [], []
    count = 0

    def quad(a, b, c, d, color):
        i = len(verts)
        verts.extend((a, b, c, d))
        faces.append((i, i + 1, i + 2, i + 3))
        colors.append(color)

    def box(x, z, y, w, d, h, front, side=None, roof=None):
        i = len(verts)
        l, r, a, b, t = x - w / 2, x + w / 2, z - d / 2, z + d / 2, y + h
        verts.extend(((l, y, a), (r, y, a), (r, t, a), (l, t, a), (l, y, b), (r, y, b), (r, t, b), (l, t, b)))
        faces.extend(
            (
                (i, i + 3, i + 2, i + 1),
                (i + 4, i + 5, i + 6, i + 7),
                (i, i + 4, i + 7, i + 3),
                (i + 1, i + 2, i + 6, i + 5),
                (i + 3, i + 7, i + 6, i + 2),
                (i, i + 1, i + 5, i + 4),
            )
        )
        side = front if side is None else side
        colors.extend((front, front, side, side, front if roof is None else roof, 0))

    def tower(x, z, w, d, h, spire=False):
        nonlocal count
        count += 1
        front, side, roof = rng.choice(
            ((7, 8, 6), (8, 10, 7), (9, 10, 16), (6, 8, 6), (8, 9, 7), (10, 20, 9), (7, 9, 6))
        )
        glow = rng.choice((13, 14, 15, 16, 17, 18, 19, 21))
        box(x, z, 0.05, w, d, h, front, side, roof)
        # Rows of glass are split so the lit and unlit rooms mix at night.
        cols = 3 if w > 0.68 else 2
        floors = max(1, int(h / 0.21))
        for j in range(floors):
            y = 0.10 + j * h / floors
            for k in range(cols):
                l = x - w * 0.43 + k * (w * 0.86) / cols
                r = l + w * 0.72 / cols
                color = rng.choice((15, glow, glow, 21)) if rng.random() < 0.43 else 20
                f = z + d / 2 + 0.002
                quad((l, y, f), (r, y, f), (r, y + 0.087, f), (l, y + 0.087, f), color)
            color = glow if rng.random() < 0.33 else 20
            for direction in (-1, 1):
                f = x + direction * (w / 2 + 0.002)
                a, b = z + direction * d * 0.39, z - direction * d * 0.39
                quad((f, y, a), (f, y, b), (f, y + 0.064, b), (f, y + 0.064, a), color)
            f = z - d / 2 - 0.002
            l, r = x - 0.38 * w, x + 0.38 * w
            quad((r, y, f), (l, y, f), (l, y + 0.079, f), (r, y + 0.079, f), color)
        if h > 1.5:
            box(x, z, h + 0.05, w * 0.72, d * 0.75, 0.15, side, front, roof)
            box(x, z, h + 0.2, w * 0.74, d * 0.77, 0.047, glow)
            if spire:
                for j in range(3):
                    s = 0.62 - j * 0.15
                    box(x, z, h + 0.247 + j * 0.32, w * s, d * s, 0.32, front, side, glow)
                box(x, z, h + 1.2, 0.055, 0.055, 0.7, 14)
                box(x, z, h + 1.9, 0.09, 0.09, 0.1, 21)
            elif rng.random() < 0.44:
                box(x, z, h + 0.25, 0.053, 0.053, 0.41, side, side, 17)
        if h > 2.3:
            box(x - w * 0.43, z + d / 2, 0.09, 0.04, 0.04, h * 0.96, glow)

    length, sectors = 24 * math.pi, 56
    pitch = length / sectors
    for i in range(sectors):
        x = (i - (sectors - 1) / 2) * pitch
        # Subdivide the deck so it still bends cleanly at 360 degrees.
        for j in (-1, 1):
            u = x + j * pitch / 4
            box(u, 0, -0.66, pitch / 2, 10.8, 0.66, 1, 1, 2)
            box(u, 0, -0.79, pitch / 2, 10.56, 0.14, 0, 0, 1)
            box(u, 0, 0.001, pitch / 2, 1.63, 0.026, 4)
            for bank in (-1, 1):
                box(u, bank * 0.94, 0, pitch / 2, 0.14, 0.12, 8, 8, 14)
                box(u, bank * 5.32, -0.43, pitch / 2, 0.21, 0.064, 19)
                box(u, bank * 5.34, -0.10, pitch / 2, 0.21, 0.038, 14)
                box(u, bank * 3.04, 0.001, pitch / 2, 0.045, 0.009, 15)
                box(u, bank * 4.99, 0.31, pitch / 2, 0.22, 0.10, 1, 1, 13)
                box(u, bank * 4.99, 0.42, pitch / 2, 0.055, 0.02, 21)
        for lane in range(5):
            box(
                x + rng.uniform(-0.40, 0.40),
                rng.uniform(-0.68, 0.68),
                0.03,
                rng.uniform(0.09, 0.38),
                0.026,
                0.006,
                rng.choice((5, 9, 19)),
            )
        if i % 7 == 2:
            box(x, 0, 0.22, 0.56, 2.42, 0.125, 8, 13, 2)
            for sign in (-1, 1):
                box(x + 0.26 * sign, 0, 0.345, 0.037, 2.4, 0.055, 15)
                box(x, 0.54 * sign, 0.026, 0.31, 0.13, 0.20, 1)
        for sign in (-1, 1):
            box(x, sign * 4.99, 0, 0.13, 0.13, 0.31, 1)
            if i % 8 in (1, 2, 3):
                box(x, sign * 4.99, 0.44, pitch * 0.93, 0.23, 0.18, 15, 13, 7)
                box(x, sign * 5.11, 0.49, pitch * 0.8, 0.01, 0.075, 19)
            for j in range(4):
                z = sign * (1.51 + 0.971 * j)
                box(x, z, 0, pitch * 0.86, 0.88, 0.05, 8, 3, 3)
                peak = j == 1 and i % 14 == (0 if sign > 0 else 7)
                if (i % 7 == 2 and j == 0) or (rng.random() < 0.13 and not peak):
                    box(x, z, 0.05, pitch * 0.84, 0.85, 0.012, 11)
                    for _ in range(4):
                        size = rng.uniform(0.12, 0.25)
                        box(
                            x + rng.uniform(-0.37, 0.37),
                            z + rng.uniform(-0.24, 0.24),
                            0.065,
                            size,
                            size,
                            size * 1.35,
                            11,
                            11,
                            12,
                        )
                    continue
                h = 0.29 + 2.85 * rng.random() ** 2 * (0.66 + 0.34 * math.cos(i * 0.46 + sign * 1.7))
                if j == 3:
                    h *= 0.54
                if peak:
                    h = 4.25
                if h < 1.22 and rng.random() < 0.62:
                    for k in (-1, 1):
                        tower(x + k * 0.264, z, 0.431, 0.63, h * rng.uniform(0.7, 1.25))
                else:
                    tower(x, z, rng.uniform(0.62, 1.04), rng.uniform(0.57, 0.78), h, peak)
        # Mechanical ribs under the surface, also visible from outside the ring.
        box(x, 0, -0.88, 0.13, 10.47, 0.1, 1)
        for lane in range(6):
            z = -4.34 + lane * 1.73
            box(x, z, -0.87, pitch * 0.76, 1.52, 0.10, 8, 1, 0)
            box(x, z, -0.887, pitch * 0.57, 0.055, 0.02, 19 if lane % 2 else 14)
    return verts, faces, colors, count


def build():
    import bpy

    scene = bpy.context.scene
    for obj in tuple(scene.objects):
        bpy.data.objects.remove(obj, do_unlink=True)
    verts, faces, colors, count = geometry()
    mesh = bpy.data.meshes.new("Districts")
    mesh.from_pydata(verts, [], faces)
    for (name, *_), color in zip(SWATCHES, palette()):
        mat = bpy.data.materials.new(name)
        mat.diffuse_color = color
        mesh.materials.append(mat)
    mesh.polygons.foreach_set("material_index", colors)
    mesh.update()
    obj = bpy.data.objects.new("Rift City", mesh)
    scene.collection.objects.link(obj)
    obj.rotation_euler.x = math.pi / 2
    obj["Buildings"] = count
    bend = obj.modifiers.new("City curvature", "SIMPLE_DEFORM")
    bend.deform_method = "BEND"
    bend.deform_axis = "Z"
    bend.angle = 0
    bpy.context.view_layer.objects.active = obj
    obj.select_set(True)
    scene.view_settings.view_transform = "Standard"
    scene.world.color = (0.002, 0.005, 0.016)
    scene.render.engine = "BLENDER_WORKBENCH"
    shade(scene.display.shading)
    return obj


def shade(shading):
    shading.light = "FLAT"
    shading.color_type = "MATERIAL"
    shading.show_object_outline = False
    shading.background_type = "WORLD"
    shading.show_cavity = True
    shading.cavity_type = "WORLD"
    shading.cavity_ridge_factor = 0.25
    shading.cavity_valley_factor = 1.4
