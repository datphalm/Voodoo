"""Fork, edit and merge a running Blender mesh with Voodoo. No add-on install."""

import argparse
import json
import math
import os
import shutil
import subprocess
import sys
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
DRIVER = ROOT / "examples/drivers/blender"
sys.path.insert(0, str(ROOT / "examples/quickstart"))
sys.path.insert(0, str(DRIVER))
from city import palette
from common import session

NODE = "blender/mesh"


def blender_path(value):
    if value:
        exe = Path(value).expanduser().resolve(strict=True)
        if not exe.is_file():
            raise ValueError("--blender must point to the Blender executable")
        return exe
    found = shutil.which("blender")
    if found:
        return Path(found).resolve()
    candidates = [
        Path(os.getenv("ProgramFiles", "C:/Program Files")) / "Blender Foundation/Blender 4.5/blender.exe",
        Path("/Applications/Blender.app/Contents/MacOS/Blender"),
    ]
    for path in candidates:
        if path.is_file():
            return path.resolve()
    raise ValueError("Install Blender 4.5 LTS or pass --blender and the path to its executable.")


def require(condition, message):
    if not condition:
        raise RuntimeError(message)


class Rift:
    def __init__(self, runtime, exe, selection=False, background=False):
        self.runtime = runtime
        self.selection = selection
        self.report = {"runs": []}
        hello = runtime.run(
            "vdp",
            "connect",
            "--command",
            sys.executable,
            "--",
            "-B",
            "-E",
            "-S",
            DRIVER / "driver.py",
            exe,
            "selection" if selection else "city",
            "background" if background else "window",
        )
        require(hello["driver"] == "blender" and hello["version"] == 1, "Wrong VDP handshake.")
        self.query()  # Start the private instance before binding its selection.
        if selection and not background:
            print("In the new window, select a local mesh in Object Mode (XYZ Euler).")
            input("Press Enter here to bind that object. The default cube works too. ")
        until = time.monotonic() + 45
        while time.monotonic() < until:
            nodes = self.query()
            if nodes:
                break
            time.sleep(0.12)
        else:
            raise RuntimeError("Blender did not finish starting within 45 seconds.")
        require(len(nodes) == 1 and nodes[0]["id"] == NODE, "Expected one Blender mesh.")
        self.identity = nodes[0]["attributes"]
        self.report["object"] = nodes[0]["name"]
        self.report.update({k: v for k, v in self.identity.items() if k != "recovery"})
        if not background:
            print("Blender recovery directory /", Path(tempfile.gettempdir()) / self.identity["recovery"])
        self.watch = [c["name"] for c in nodes[0]["cells"] if c["writable"]]
        scope = {"cells": [{"node": NODE, "name": key} for key in self.watch]}
        self.branches = runtime.run("branch", "list", "--scope", json.dumps(scope))
        print(f"Blender {self.identity['version']} / PID {self.identity['pid']} / {nodes[0]['name']}")
        print("Watching", ", ".join(self.watch), flush=True)

    def query(self):
        return self.runtime.run("graph", "query", "mesh", "--provider", "blender")

    def branch(self, op, *args):
        print("voodoo branch", op, *args, flush=True)
        result = self.runtime.run("branch", op, *args)
        if op != "diff":
            self.branches = result
        return result

    def read(self, key):
        return self.runtime.run("graph", "read", NODE, key)

    def write(self, key, value, expected=None):
        if expected is None:
            expected = self.read(key)["revision"]
        return self.runtime.run(
            "graph",
            "write",
            NODE,
            key,
            "--value",
            json.dumps(value, allow_nan=False, separators=(",", ":")),
            "--expected",
            str(expected),
        )["value"]

    def snapshot(self, label):
        nodes = self.query()
        require(
            len(nodes) == 1 and nodes[0]["attributes"] == self.identity,
            "Blender process or bound mesh changed.",
        )
        values = {cell["name"]: cell["value"] for cell in nodes[0]["cells"]}
        record = {"label": label, "values": values, "branches": self.branches}
        self.report["runs"].append(record)
        print(label, "/", values["geometry"]["evaluated"][:12], flush=True)
        return values

    def refused(self, expected, *args):
        result = subprocess.run(
            [self.runtime.cli, *args],
            cwd=self.runtime.dir,
            env=self.runtime.env,
            capture_output=True,
            timeout=45,
            check=False,
        )
        message = result.stderr.decode("utf-8", errors="replace")
        require(result.returncode and expected in message, f"Expected {expected!r}, got {message!r}")
        print("Refused as expected /", expected, flush=True)

    def fold(self, angle, frames):
        print(f"voodoo graph write {NODE} bend / {math.degrees(angle):.0f} degrees", flush=True)
        cell = self.read("bend")
        for i in range(1, frames + 1):
            t = 0.5 - 0.5 * math.cos(math.pi * i / frames)
            self.write("bend", cell["value"] * (1 - t) + angle * t, cell["revision"] + i - 1)

    def check_vertices(self, original):
        # These are the actual vertices of the factory cube. Check Blender's
        # evaluated geometry, not only the changes sent to the driver.
        self.branch("fork", "corner_a")
        self.write("vertex_0", [1.5, 1, 2])
        a = self.snapshot("corner_a")
        self.branch("checkout", "main")
        require(self.snapshot("cube reset") == original, "First corner did not restore.")
        self.branch("fork", "corner_b")
        self.write("vertex_6", [-2, -1, 1.5])
        b = self.snapshot("corner_b")
        self.branch("fork", "sculpt")
        self.branch("merge", "corner_a")
        combined = self.snapshot("sculpt")
        require(
            combined == {**b, "vertex_0": a["vertex_0"], "geometry": combined["geometry"]},
            "Unexpected changes after merging cube vertices.",
        )
        require(
            len({s["geometry"]["evaluated"] for s in (a, b, original, combined)}) == 4,
            "Expected four distinct cube meshes.",
        )
        self.branch("checkout", "main")
        self.branch("fork", "other_corner_a")
        self.write("vertex_0", [0.25, 0.25, 0.25])
        before = self.snapshot("same vertex")
        self.refused("branch merge conflict", "branch", "merge", "corner_a")
        require(self.snapshot("vertex conflict") == before, "A vertex changed during conflict.")
        self.branch("checkout", "sculpt")
        require(self.snapshot("sculpt revisited") == combined, "Lost a merged vertex.")
        self.branch("checkout", "main")
        require(self.snapshot("cube restored") == original, "Cube did not restore.")

    def play(self, check=False, hold=time.sleep):
        first = self.snapshot("main")
        shape, look = ("scale", "location") if self.selection else ("bend", "materials")
        if not check:
            hold(1.5)
        self.branch("fork", "orbit")
        if self.selection:
            self.write(shape, [1, 1, 2.5])
        else:
            self.fold(math.tau, 1 if check else 42)
        orbit = self.snapshot("orbit")
        require(orbit[shape] != first[shape] and first[look] == orbit[look], "First branch failed.")
        if not self.selection:
            require(
                orbit["geometry"]["evaluated"] != first["geometry"]["evaluated"]
                and orbit["geometry"]["original"] == first["geometry"]["original"],
                "Expected a non-destructive change in evaluated coordinates.",
            )
        if not check:
            hold(2)
        self.branch("checkout", "main")
        require(self.snapshot("restored") == first, "Checkout did not restore the starting values.")
        if not check:
            hold(1)
        self.branch("fork", "night")
        self.write(look, [2.0, 0, 0] if self.selection else palette(True))
        night = self.snapshot("night")
        require(night[look] != first[look] and night[shape] == first[shape], "Second branch failed.")
        if not check:
            hold(2)
        self.branch("fork", "fusion")
        heads = self.branch("merge", "orbit")
        active = next(b for b in heads if b["current"])
        require(
            active["name"] == "fusion" and active["mergedFrom"] == "orbit" and len(active["parents"]) == 2,
            "Expected a two-parent revision.",
        )
        fusion = self.snapshot("fusion")
        require(fusion == {**orbit, look: night[look]}, "The merged Blender values do not match.")
        print("Verified both edits in the same object. Both original branches are still available.")
        if check:
            self.branch("checkout", "main")
            self.branch("fork", "opposite")
            self.write(shape, [1, 1, 0.5] if self.selection else -math.pi)
            before = self.snapshot("opposite")
            self.refused("branch merge conflict", "branch", "merge", "orbit")
            self.refused(
                "changed since last read",
                "graph",
                "write",
                NODE,
                shape,
                "--expected",
                "0",
                "--value",
                json.dumps(first[shape]),
            )
            require(self.snapshot("after conflict") == before, "Conflict changed the object.")
            for branch, expected in (("night", night), ("orbit", orbit), ("fusion", fusion), ("main", first)):
                self.branch("checkout", branch)
                require(self.snapshot("revisit " + branch) == expected, f"Lost {branch} values.")
            if self.selection:
                self.check_vertices(first)
            else:
                for name, angle in (("positive_limit", 720), ("negative_limit", -720)):
                    self.branch("fork", name)
                    self.fold(math.radians(angle), 1)
                    limit = self.snapshot(name)
                    require(math.isclose(math.degrees(limit["bend"]), angle, abs_tol=0.0001), "Wrong angle.")
                    self.branch("checkout", "main")
                    self.branch("checkout", name)
                    require(self.snapshot("revisit " + name) == limit, "Lost the angle at the limit.")
                    self.branch("checkout", "main")
                require(self.snapshot("city restored") == first, "City did not restore.")
            self.report["verified"] = True
        return self.report

    def interactive(self):
        print("Edit the mesh in Blender, then enter one of the following here.")
        print("list | fork NAME | checkout NAME | merge NAME | checkpoint | rewind | diff A B | read | quit")
        if not self.selection:
            print("bend DEGREES | day | night")
        if "vertex_0" in self.watch:
            print("vertex INDEX X Y Z  /  or move vertices in Blender and return to Object Mode")
        print("Save a copy in Blender before quitting if you want to keep this version.")
        while True:
            active = next(b["name"] for b in self.branches if b["current"])
            line = input(f"rift / {active} > ").split()
            if not line:
                continue
            op, *args = line
            try:
                if op in ("quit", "exit"):
                    break
                if op == "read":
                    print(json.dumps(self.snapshot(active), indent=2))
                elif op == "vertex" and len(args) == 4 and "vertex_" + args[0] in self.watch:
                    self.write("vertex_" + args[0], [float(coord) for coord in args[1:]])
                elif not self.selection and op == "bend" and len(args) == 1:
                    degrees = float(args[0])
                    if not -720 <= degrees <= 720:
                        raise ValueError("Use an angle from -720 to 720 degrees.")
                    self.fold(math.radians(degrees), 1)
                elif not self.selection and op in ("day", "night"):
                    self.write("materials", palette(op == "night"))
                elif op in ("list", "checkpoint", "rewind", "fork", "merge", "checkout", "diff"):
                    if any(arg.startswith("-") for arg in args):
                        raise ValueError("Use plain branch names.")
                    answer = self.branch(op, *args)
                    if op == "diff":
                        print(json.dumps([c for c in answer or [] if c["layer"] == "vdp"], indent=2))
                    else:
                        print("  ".join(("* " if b["current"] else "") + b["name"] for b in answer))
                else:
                    print("Unknown command. Enter list to show branches or quit to end.")
            except ValueError as error:
                print(error)
            except subprocess.CalledProcessError:
                # The CLI already printed the failed operation and its reason.
                continue


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--blender", help="path to Blender 4.5 LTS")
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument(
        "--check", action="store_true", help="verify the city and untouched default cube without a UI"
    )
    mode.add_argument(
        "--selection", action="store_true", help="bind your selection in a fresh factory window"
    )
    mode.add_argument("--manual", action="store_true", help="start the city without autoplay")
    parser.add_argument("--report", type=Path, help="write --check evidence to a new JSON file")
    args = parser.parse_args()
    if args.report and not args.check:
        parser.error("--report requires --check")
    exe = blender_path(args.blender)
    reports = []
    for selection in (False, True) if args.check else (args.selection,):
        with session() as runtime:
            demo = Rift(runtime, exe, selection, args.check)
            if args.check:
                reports.append(demo.play(check=True))
            else:
                if not args.manual and not args.selection:
                    demo.play()
                demo.interactive()
    if args.report:
        with args.report.open("x", encoding="utf-8") as file:
            json.dump(reports, file, ensure_ascii=False, indent=2)
    if args.check:
        print("PASS / city and cube / fork, merge, vertex conflict, stale write and checkout")


if __name__ == "__main__":
    try:
        main()
    except (KeyboardInterrupt, EOFError):
        print("Ending Rift.")
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        sys.exit(str(error))
