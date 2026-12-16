"""VDP v1 methods for a bounded set of live Blender properties.

A property supplies read(), write(value) and valid(value). Blender owns the
values. A revision advances on our writes and on observed manual edits.
"""

import math
from array import array

# Blender stores the inclusive ±720° endpoints as float32 radians. Their
# magnitude is slightly larger than Python's double-precision 4*pi.
BEND_LIMIT = array("f", [4 * math.pi])[0]

METHODS = ("graph.query", "state.read", "state.write", "rollback")
NODE = "mesh"


class Refused(Exception):
    def __init__(self, message, code=-32602):
        super().__init__(message)
        self.code = code


def number(x, low, high):
    return type(x) in (float, int) and low <= x <= high and math.isfinite(x)


def bend_angle(value):
    return number(value, -BEND_LIMIT, BEND_LIMIT)


def vector(value, length=3, low=-10000, high=10000):
    return type(value) is list and len(value) == length and all(number(x, low, high) for x in value)


class Property:
    def __init__(self, read, write=None, valid=None):
        self.read = read
        self.write = write
        self.valid = valid
        self.last = read()
        self.revision = self.generation = 0

    def observe(self):
        current = self.read()
        if current != self.last:
            self.revision += 1
            # Never unwind a receipt through an intervening manual edit.
            self.generation += 1
            self.last = current
        return current

    def set(self, value):
        self.write(value)
        self.last = self.read()  # Blender stores most numeric fields as float32.
        self.revision += 1


class Mesh:
    def __init__(self, name, attrs, fields, check):
        self.name, self.attrs, self.fields = name, attrs, fields
        self.check = check
        self.undo = []
        self.sequence = 0

    def cell(self, name):
        prop = self.fields[name]
        return {
            "name": name,
            "value": prop.observe(),
            "revision": prop.revision,
            "writable": prop.write is not None,
        }

    def handle(self, method, params):
        if type(params) is not dict:
            raise Refused("invalid parameters")
        if method not in METHODS:
            raise Refused("unknown method", -32601)
        self.check()
        if method == "graph.query":
            cells = [self.cell(key) for key in self.fields]
            return [
                {
                    "id": NODE,
                    "provider": "blender",
                    "kind": "vdp",
                    "role": "mesh",
                    "name": self.name,
                    "attributes": self.attrs,
                    "cells": cells,
                    "revision": sum(c["revision"] for c in cells),
                }
            ]
        if method == "rollback":
            if not self.undo or params != {"undoId": self.undo[-1][0]}:
                raise Refused("expected the newest outstanding receipt")
            self.rollback()
            return {"restored": True}

        ref = params.get("cell") if method == "state.write" else params
        if (
            type(ref) is not dict
            or set(ref) != {"node", "name"}
            or ref["node"] != NODE
            or type(ref["name"]) is not str
            or ref["name"] not in self.fields
        ):
            raise Refused("unknown mesh property")
        name = ref["name"]
        if method == "state.read":
            return self.cell(name)

        prop, value = self.fields[name], params.get("value")
        if not prop.write or params.keys() - {"cell", "value", "expected"} or not prop.valid(value):
            raise Refused("unsupported mesh value")
        before = prop.observe()
        expected = params.get("expected", prop.revision)
        if type(expected) is not int or expected != prop.revision:
            raise Refused("mesh changed since last read")
        if len(self.undo) >= 4096:
            raise Refused("mesh journal full", -32000)
        self.sequence += 1
        token = str(self.sequence)
        self.undo.append((token, prop, prop.generation, before))
        try:
            prop.set(value)
        except Exception:
            prop.set(before)
            self.undo.pop()
            raise
        return {"value": prop.last, "undoId": token}

    def rollback(self):
        _, prop, generation, before = self.undo[-1]
        prop.observe()
        if prop.generation != generation:
            raise Refused("preserved a newer Blender edit", -32000)
        prop.set(before)
        if prop.last != before:
            raise Refused("Blender did not restore the property", -32000)
        self.undo.pop()

    def restore(self):
        # Independent properties may still be restored after manual edits.
        if self.undo:
            self.check()
        while self.undo:
            _, prop, generation, _ = self.undo[-1]
            prop.observe()
            if prop.generation != generation:
                self.undo.pop()
            else:
                self.rollback()
