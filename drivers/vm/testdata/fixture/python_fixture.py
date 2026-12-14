"""Isolated CPython 3.14 child. Only its fixed module and Player are observable."""
import ctypes
import gc
import json
import os
from pathlib import Path
import re
import sys
import weakref


class Player:
    def __init__(self):
        self.score = 100


class Observation(ctypes.Structure):
    _fields_ = [
        ("level", ctypes.c_int32), ("score", ctypes.c_int32),
        ("gil_before", ctypes.c_int), ("gil_during", ctypes.c_int),
        ("gil_after", ctypes.c_int),
    ]


if len(sys.argv) != 1 or sys.version_info[:2] != (3, 14) or not sys._is_gil_enabled():
    raise SystemExit("Expected a standard CPython 3.14 runtime")

level = 7
player = Player()
original = weakref.ref(player)
library = ctypes.CDLL(str(Path(__file__).resolve().with_name("python-adapter.dll")))
observe = library.fixture_state
observe.argtypes = [ctypes.c_int, ctypes.c_int32, ctypes.POINTER(Observation)]
observe.restype = ctypes.c_int
collections = 0
pattern = re.compile(r"set (root level|player score) (0|-?[1-9][0-9]{0,9})")


def gc_count():
    return gc.get_stats()[2]["collections"]


def dispatch(command):
    global collections
    op, value = 0, 0
    if command == "gc":
        previous = gc_count()
        gc.collect(2)
        if gc_count() <= previous:
            raise RuntimeError("full Python GC did not complete")
        collections += 1
    elif command != "status":
        match = pattern.fullmatch(command)
        if not match:
            raise ValueError("invalid Python fixture command")
        op = 1 if match[1] == "root level" else 2
        value = int(match[2])
        if not -(2**31) <= value < 2**31:
            raise ValueError("outside int32")
    sample = Observation()
    rc = observe(op, value, ctypes.byref(sample))
    if rc:
        raise RuntimeError(f"CPython C API failed ({rc})")
    if (sample.gil_before, sample.gil_during, sample.gil_after) != (0, 1, 0):
        raise RuntimeError("GIL acquisition or release failed")
    if original() is not player or (sample.level, sample.score) != (level, player.score):
        raise RuntimeError("Python and native observations diverged")
    return {
        "pid": os.getpid(), "collections": collections,
        "evidence": {
            "runtime": f"CPython {sys.version.split()[0]}",
            "gcCount": gc_count(), "identity": hex(id(player)),
            "adapter": "python314.dll", "gilBefore": bool(sample.gil_before),
            "gilDuring": bool(sample.gil_during), "gilAfter": bool(sample.gil_after),
            "module": __name__, "class": player.__class__.__name__,
            "weakRefAlive": original() is player,
        },
        "nodes": [
            {"id": "root", "role": "module", "name": __name__,
             "cells": {"level": sample.level}, "writable": ["level"]},
            {"id": "player", "parent": "root", "role": "instance",
             "name": player.__class__.__name__, "cells": {"score": sample.score},
             "writable": ["score"]},
        ],
    }


while raw := sys.stdin.buffer.readline(129):
    if len(raw) == 129 and not raw.endswith(b"\n"):
        while raw and not raw.endswith(b"\n"):
            raw = sys.stdin.buffer.readline(129)
        if not raw:
            raise SystemExit(1)
        raw = b"\n"
    if not raw.endswith(b"\n"):
        raise SystemExit(1)
    try:
        line = raw[:-1].removesuffix(b"\r").decode("ascii")
        result = dispatch(line)
    except (ValueError, RuntimeError) as exc:
        result = {"error": str(exc)}
    print(json.dumps(result, separators=(",", ":")), flush=True)
