"""VDP behavior and scene checks without Blender, a window or an internet connection."""

import math
import unittest
from array import array
from unittest.mock import patch

import rift
from city import geometry, palette
from properties import Mesh, Property, Refused, bend_angle, vector


class RiftTest(unittest.TestCase):
    def setUp(self):
        self.points = {"vertex_0": [1, 1, 1], "vertex_1": [1, 1, -1]}
        self.valid = True

        def check():
            if not self.valid:
                raise Refused("changed topology")

        def field(key):
            return Property(
                lambda: list(self.points[key]), lambda value: self.points.update({key: list(value)}), vector
            )

        fields = {key: field(key) for key in self.points}
        fields["geometry"] = Property(lambda: {"vertices": len(self.points)})
        self.mesh = Mesh("Cube", {}, fields, check)
        self.ref = {"node": "mesh", "name": "vertex_0"}

    def write(self, value, **args):
        return self.mesh.handle("state.write", {"cell": self.ref, "value": value, **args})

    def test_city(self):
        verts, faces, colors, count = geometry()
        self.assertEqual((len(verts), len(faces), len(colors), count), (73920, 36348, 36348, 562))
        self.assertEqual(len(palette()), 22)
        self.assertNotEqual(palette(), palette(True))
        self.assertEqual(set(colors), set(range(22)))
        self.assertTrue(all(len(face) == 4 and all(0 <= i < len(verts) for i in face) for face in faces))
        self.assertAlmostEqual(max(v[0] for v in verts) - min(v[0] for v in verts), 24 * math.pi)

    def test_bend_limit_round_trips_blender_float32(self):
        for sign in (-1, 1):
            endpoint = math.radians(sign * 720)
            stored = array("f", [endpoint])[0]
            self.assertTrue(bend_angle(endpoint))
            self.assertTrue(bend_angle(stored))
            self.assertFalse(bend_angle(stored + sign * 1e-6))
        for invalid in [True, None, "0", math.inf, math.nan]:
            self.assertFalse(bend_angle(invalid))

    def test_revisions_and_manual_edits(self):
        (node,) = self.mesh.handle("graph.query", {})
        self.assertEqual(node["revision"], 0)
        self.write([3, 4, 5], expected=0)
        self.points["vertex_0"] = [9, 9, 9]
        with self.assertRaisesRegex(Refused, "changed"):
            self.write([4, 5, 6], expected=1)
        self.assertEqual(self.mesh.handle("state.read", self.ref)["revision"], 2)
        self.write([5, 6, 7], expected=2)
        self.mesh.restore()
        self.assertEqual(self.points["vertex_0"], [9, 9, 9])

    def test_stacked_receipts(self):
        one = self.write([2, 2, 2])
        two = self.write([3, 3, 3], expected=1)
        with self.assertRaises(Refused):
            self.mesh.handle("rollback", {"undoId": one["undoId"]})
        self.mesh.handle("rollback", {"undoId": two["undoId"]})
        self.assertEqual(self.points["vertex_0"], [2, 2, 2])
        self.mesh.restore()
        self.assertEqual(self.points["vertex_0"], [1, 1, 1])
        self.assertEqual(self.mesh.handle("state.read", self.ref)["revision"], 4)

    def test_restore_preserves_newer_blender_edits(self):
        self.write([4, 5, 6])
        self.write([7, 8, 9], cell={**self.ref, "name": "vertex_1"})
        self.points["vertex_1"] = [9, 9, 9]
        with self.assertRaisesRegex(Refused, "preserved"):
            self.mesh.handle("rollback", {"undoId": "2"})
        self.mesh.restore()
        self.assertEqual(self.points, {"vertex_0": [1, 1, 1], "vertex_1": [9, 9, 9]})

    def test_invalid_writes_are_non_mutating(self):
        for x in [
            True,
            None,
            "1",
            [],
            [1, 2],
            [1, 2, 3, 4],
            [True, 1, 1],
            [1, 2, float("nan")],
            [1, 2, float("inf")],
            [1, 2, -10001],
            [10**420, 0, 0],
        ]:
            with self.assertRaises(Refused):
                self.write(x)
        for kw in [{"expected": v} for v in (None, True, -1, 1.0, 3)] + [
            {"cell": {"node": "other", "name": "vertex_0"}},
            {"cell": {"node": "mesh", "name": "geometry"}},
            {"cell": {**self.ref, "name": "unknown"}},
            {"extra": 42},
        ]:
            with self.assertRaises(Refused):
                self.write([1, 0, 0], **kw)
        self.assertEqual(self.mesh.undo, [])
        self.assertEqual(self.mesh.handle("state.read", self.ref)["revision"], 0)

    def test_changed_topology(self):
        self.valid = False
        with self.assertRaisesRegex(Refused, "topology"):
            self.write([1, 0, 0])
        self.assertEqual(self.mesh.undo, [])

    def test_partial_write_restores_before_value(self):
        field = self.mesh.fields["vertex_0"]
        setter = field.write

        def interrupt(value):
            setter(value)
            if value == [0, 0, 0]:
                raise ValueError("failed after assignment")

        field.write = interrupt
        with self.assertRaises(ValueError):
            self.write([0, 0, 0])
        self.assertEqual(self.points["vertex_0"], [1, 1, 1])
        self.assertEqual(self.mesh.undo, [])

    def test_selection_uses_factory_instance_and_excludes_read_only_cells(self):
        class Fixture:
            def run(self, *args):
                calls.append(args)
                if args[:2] == ("vdp", "connect"):
                    return {"driver": "blender", "version": 1}
                if args[:2] == ("graph", "query"):
                    return [
                        {
                            "id": "blender/mesh",
                            "name": "Cube",
                            "attributes": {"pid": 10, "version": "4.5"},
                            "cells": [
                                {"name": "scale", "writable": True},
                                {"name": "geometry", "writable": False},
                            ],
                        }
                    ]
                return [{"name": "main", "current": True}]

        calls = []
        with patch("builtins.input", side_effect=AssertionError("background should not prompt")):
            driver = rift.Rift(Fixture(), "blender", selection=True, background=True)
        self.assertEqual(driver.watch, ["scale"])
        self.assertEqual(calls[0][-2:], ("selection", "background"))
        self.assertNotIn("geometry", calls[-1][-1])


if __name__ == "__main__":
    unittest.main()
