"""Run inside a fresh Blender instance. Only Blender's main thread touches bpy."""

import hashlib
import json
import math
import os
import sys
from array import array
from multiprocessing import connection
from pathlib import Path

import bpy
from mathutils import Quaternion, Vector

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import city
from properties import Mesh, Property, Refused, bend_angle, vector


def geometry(obj):
    """Hash actual positions from the dependency graph, independent of the UI."""

    def positions(mesh):
        values = array("f", [0]) * (len(mesh.vertices) * 3)
        mesh.vertices.foreach_get("co", values)
        return hashlib.sha256(values).hexdigest()

    evaluated = obj.evaluated_get(bpy.context.evaluated_depsgraph_get()).data
    return {
        "original": positions(obj.data),
        "evaluated": positions(evaluated),
        "vertices": len(evaluated.vertices),
        "faces": len(evaluated.polygons),
    }


def viewport(angle):
    """Frame the sample without changing camera objects or installing keyframes."""
    if bpy.app.background:
        return
    t = min(1, abs(angle) / math.tau)
    height = 6 * (1 - math.cos(math.pi * t)) / t if t > 0.001 else 0
    for area in bpy.context.screen.areas:
        if area.type != "VIEW_3D":
            continue
        region = area.spaces.active.region_3d
        region.view_location = (0, 0, math.copysign(height, angle) + 1.3 * (1 - t))
        region.view_distance = 28 + 15 * t + 8 * math.sin(math.pi * t)
        direction = Vector((-22 + 5 * t, 18 + 32 * t, -10 - 5 * t))
        roll = Quaternion((0, 0, 1), math.radians(-8 + 25 * t))
        region.view_rotation = direction.to_track_quat("-Z", "Y") @ roll
        area.tag_redraw()


def bind(obj, frame=False):
    if (
        obj is None
        or obj.type != "MESH"
        or obj.library
        or obj.data.library
        or obj.mode != "OBJECT"
        or obj.rotation_mode != "XYZ"
    ):
        raise Refused("select a local mesh in Object Mode with XYZ Euler rotation")
    data = obj.data
    bend = next((m for m in obj.modifiers if m.type == "SIMPLE_DEFORM" and m.deform_method == "BEND"), None)
    mats = tuple(slot.material for slot in obj.material_slots)
    # Do not recolor another object's materials through a shared data block.
    include = (
        0 < len(mats) <= 64 and data.users == 1 and all(m and not m.library and m.users == 1 for m in mats)
    )

    # Small, single-user meshes get an independent cell per vertex. Guard
    # connectivity as well as vertex count before addressing a saved index.
    def topology():
        if data.users != 1 or data.shape_keys or len(data.vertices) > 32:
            return None
        return (
            len(data.vertices),
            tuple(tuple(e.vertices) for e in data.edges),
            tuple(tuple(p.vertices) for p in data.polygons),
        )

    original_topology = topology()

    def check():
        if (
            obj.data != data
            or obj.mode != "OBJECT"
            or obj.rotation_mode != "XYZ"
            or bpy.context.scene.objects.get(obj.name) != obj
        ):
            raise Refused("the bound mesh changed or left Object Mode", -32000)
        if original_topology is not None and topology() != original_topology:
            raise Refused("mesh topology or ownership changed", -32000)
        if bend is not None and (obj.modifiers.get(bend.name) != bend or bend.deform_method != "BEND"):
            raise Refused("the bound Bend modifier changed", -32000)
        if include and (
            tuple(slot.material for slot in obj.material_slots) != mats
            or data.users != 1
            or any(m.users != 1 for m in mats)
        ):
            raise Refused("material slots changed or are now shared", -32000)

    def transform(key):
        return Property(lambda: list(getattr(obj, key)), lambda v: setattr(obj, key, v), vector)

    def vertex(index):
        def move(value):
            data.vertices[index].co = value
            data.update()

        return Property(lambda: list(data.vertices[index].co), move, vector)

    def apply_angle(value):
        bend.angle = value
        if frame:
            viewport(bend.angle)

    def colors(values):
        for mat, value in zip(mats, values):
            mat.diffuse_color = value

    fields = {
        "location": transform("location"),
        "rotation": transform("rotation_euler"),
        "scale": transform("scale"),
        "geometry": Property(lambda: geometry(obj)),
    }
    if original_topology is not None:
        for index in range(len(data.vertices)):
            fields[f"vertex_{index}"] = vertex(index)
    if bend is not None:
        fields["bend"] = Property(lambda: bend.angle, apply_angle, bend_angle)
    if include:
        fields["materials"] = Property(
            lambda: [list(m.diffuse_color) for m in mats],
            colors,
            lambda v: type(v) is list and len(v) == len(mats) and all(vector(c, 4, 0, 1) for c in v),
        )
    attrs = {
        "pid": os.getpid(),
        "version": bpy.app.version_string,
        "objectId": obj.session_uid,
        "recovery": Path(bpy.app.tempdir).parent.name,
    }
    return Mesh(obj.name, attrs, fields, check)


def prepare():
    bpy.context.preferences.view.show_splash = False
    obj = city.build()
    if not bpy.app.background:
        for area in bpy.context.screen.areas:
            space = area.spaces.active
            if area.type == "VIEW_3D":
                space.overlay.show_overlays = False
                space.region_3d.view_perspective = "PERSP"
                space.shading.type = "SOLID"
                city.shade(space.shading)
            elif area.type == "PROPERTIES":
                space.context = "MODIFIER"
        viewport(0)
    return bind(obj, frame=True)


def main():
    handle, mode = sys.argv[sys.argv.index("--") + 1 :]
    channel = connection.PipeConnection if os.name == "nt" else connection.Connection
    pipe = channel(int(handle))
    mesh = prepare() if mode == "city" else None
    bpy.context.preferences.view.show_splash = False

    def tick():
        nonlocal mesh
        try:
            if not pipe.poll(0):
                return 0.01
            method, params = json.loads(pipe.recv_bytes(1 << 20))
            finish = method == "close"
            try:
                if finish:
                    if mesh:
                        mesh.restore()
                    reply = {"result": {}}
                else:
                    if mesh is None:
                        mesh = bind(bpy.context.view_layer.objects.active)
                    reply = {"result": mesh.handle(method, params)}
            except Refused as error:
                reply = {"error": str(error), "code": error.code}
            except (ReferenceError, RuntimeError, ValueError, TypeError, AttributeError):
                reply = {"error": "the Blender mesh is no longer available", "code": -32000}
            pipe.send_bytes(json.dumps(reply, allow_nan=False, separators=(",", ":")).encode())
            if not finish:
                return 0.002
        except (EOFError, OSError, ValueError):
            try:
                if mesh:
                    mesh.restore()
            finally:
                pipe.close()
            return None
        pipe.close()
        return None

    def started():
        # A cold GPU can take longer than a VDP request deadline. Report
        # readiness only once Blender has entered its UI event loop.
        pipe.send_bytes(b"ready")
        bpy.app.timers.register(tick, first_interval=0.002)

    if bpy.app.background:
        pipe.send_bytes(b"ready")
        while pipe.poll(None) and tick() is not None:
            pass
    else:
        bpy.app.timers.register(started, first_interval=0.35)


if __name__ == "__main__":
    main()
