"""Build a standalone, network-free WebAssembly and WebGL preview of Rift."""

import argparse
import base64
import gzip
import json
import os
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
sys.path.insert(0, str(ROOT / "examples/drivers/blender"))
from city import SWATCHES, geometry


def pack(data):
    return base64.b64encode(gzip.compress(data, compresslevel=9, mtime=0)).decode("ascii")


def triangles():
    verts, faces, colors, buildings = geometry()
    # Flatten quads to 6 vertices, X/Y/Z in thousandths + material index.
    record = struct.Struct("<ihhB")
    coords = [tuple(round(c * 1000) for c in vertex) for vertex in verts]
    data = bytearray()
    for face, color in zip(faces, colors, strict=True):
        for i in (0, 1, 2, 0, 2, 3):
            data.extend(record.pack(*coords[face[i]], color))
    return {
        "triangles": pack(data),
        "buildings": buildings,
        "colors": [[day, night] for _, day, night in SWATCHES],
    }


def build(path):
    goroot = Path(subprocess.check_output(["go", "env", "GOROOT"], text=True).strip())
    with tempfile.TemporaryDirectory(prefix="voodoo-rift-") as folder:
        binary = Path(folder) / "rift.wasm"
        subprocess.run(
            [
                "go",
                "build",
                "-mod=readonly",
                "-buildvcs=false",
                "-trimpath",
                "-ldflags=-s -w",
                "-o",
                binary,
                "./examples/rift",
            ],
            cwd=ROOT,
            env=dict(os.environ, GOOS="js", GOARCH="wasm", CGO_ENABLED="0"),
            check=True,
        )
        data = triangles()
        data["wasm"] = pack(binary.read_bytes())
    html = (HERE / "index.html").read_text(encoding="utf-8")
    for marker, file in (
        ("/*GO*/", goroot / "lib/wasm/wasm_exec.js"),
        ("/*LICENSE*/", goroot / "LICENSE"),
        ("/*STYLES*/", HERE / "rift.css"),
        ("/*MESH*/", HERE / "mesh.js"),
        ("/*RENDER*/", HERE / "city.js"),
        ("/*UI*/", HERE / "rift.js"),
    ):
        html = html.replace(marker, file.read_text(encoding="utf-8"))
    html = html.replace("/*DATA*/", json.dumps(data, separators=(",", ":")))
    html = html.replace("/*MIT*/", (ROOT / "LICENSE").read_text(encoding="utf-8"))
    with path.open("x", encoding="utf-8", newline="\n") as output:
        output.write(html)
    print(f"{path} / {path.stat().st_size:,} bytes")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("output", type=Path, help="a new .html path")
    build(parser.parse_args().output)
