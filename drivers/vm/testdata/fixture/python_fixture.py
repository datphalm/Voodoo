"""Isolated CPython 3.14 child. Only its fixed module and Player are observable."""
import ctypes
import gc
import json
import os
from pathlib import Path
import re
import sys
from types import ModuleType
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


if len(sys.argv) not in (1, 2) or sys.version_info[:2] != (3, 14) or not sys._is_gil_enabled():
    raise SystemExit("Expected a standard CPython 3.14 runtime")

library = ctypes.CDLL(str(Path(__file__).resolve().with_name("python-adapter.dll")))
observe = library.fixture_state
observe.argtypes = [ctypes.c_int, ctypes.c_int32, ctypes.POINTER(Observation)]
observe.restype = ctypes.c_int
collections = 0
pattern = re.compile(r"set (root level|player score) (0|-?[1-9][0-9]{0,9})")


def run_counter(file):
    # Keep this bootstrap's globals and pipes private. The C API resolves
    # __main__ to the target module for the entire session, including GC.
    path = Path(file)
    target = ModuleType("__main__")
    target.__file__ = str(path)
    sys.modules["__main__"] = target
    sys.argv = [str(path)]
    source = compile(path.read_bytes(), str(path), "exec")
    stdin, stdout = sys.stdin, sys.stdout
    try:
        sys.stdin, sys.stdout = None, sys.stderr
        exec(source, vars(target))
    finally:
        sys.stdin, sys.stdout = stdin, stdout
    if target.player.__class__.__name__ != "Player":
        raise TypeError("Expected a Player instance")
    for value in (target.level, target.player.score):
        if type(value) is not int or not -(2**31) <= value < 2**31:
            raise TypeError("Expected signed 32-bit counter fields")
    return target


launched = len(sys.argv) == 2
if launched:
    module = run_counter(sys.argv[1])
else:
    module = sys.modules["__main__"]
    level = 7
    player = Player()
original = weakref.ref(module.player)
baseline = module.level, module.player.score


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
    player = module.player
    if original() is not player or (sample.level, sample.score) != (module.level, player.score):
        raise RuntimeError("Python and native observations diverged")
    return {
        "pid": os.getpid(), "collections": collections,
        "evidence": {
            "runtime": f"CPython {sys.version.split()[0]}",
            "gcCount": gc_count(), "identity": hex(id(player)),
            "adapter": "python314.dll", "gilBefore": bool(sample.gil_before),
            "gilDuring": bool(sample.gil_during), "gilAfter": bool(sample.gil_after),
            "module": module.__name__, "class": player.__class__.__name__, "launch": launched,
            "weakRefAlive": original() is player,
        },
        "nodes": [
            {"id": "root", "role": "module", "name": module.__name__,
             "cells": {"level": sample.level}, "writable": ["level"]},
            {"id": "player", "parent": "root", "role": "instance",
             "name": player.__class__.__name__, "cells": {"score": sample.score},
             "writable": ["score"]},
        ],
    }


def serve():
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


try:
    serve()
finally:
    # Normal disconnect already unwound the receipts. A lost parent pipe
    # still leaves the managed objects at their actual post-main values.
    if module.player.score != baseline[1]:
        dispatch(f"set player score {baseline[1]}")
    if module.level != baseline[0]:
        dispatch(f"set root level {baseline[0]}")
