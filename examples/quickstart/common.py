"""Shared setup for the four local examples. No external Python packages."""
import json
import os
from contextlib import contextmanager
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
EXE = ".exe" if os.name == "nt" else ""


def build(path, package):
    subprocess.run(["go", "build", "-mod=readonly", "-o", path, package], cwd=ROOT, check=True)
    return path


class Session:
    def __init__(self, folder):
        self.dir = folder
        configured = os.getenv("VOODOO_EXAMPLE_CLI")
        self.cli = (Path(configured).resolve(strict=True) if configured
                    else build(folder / ("voodoo" + EXE), "./cmd/voodoo"))
        # Start the child CLI with a fresh profile. Keep the developer's Go
        # cache and build environment intact outside of these child calls.
        self.env = {k: v for k, v in os.environ.items() if not k.startswith("VOODOO_")}
        for key in ("LOCALAPPDATA", "APPDATA", "HOME", "XDG_CONFIG_HOME"):
            self.env[key] = str(folder)

    def run(self, *args):
        output = subprocess.check_output([self.cli, *args], cwd=self.dir, env=self.env, timeout=45)
        return json.loads(output)

    def connect(self, language="python"):
        if language == "go":
            command = build(self.dir / ("lamp" + EXE), "./examples/drivers/demo")
            args = ["--stdio"]
        elif language == "typescript":
            command = shutil.which("node")
            if not command:
                raise SystemExit("Install Node.js 24 or newer to run the TypeScript driver.")
            args = [ROOT / "sdk/vdp/ts/example_driver.js"]
        else:
            command = sys.executable
            args = ["-B", "-E", "-S", ROOT / "sdk/vdp/python/example_driver.py"]
        hello = self.run("vdp", "connect", "--command", command, "--", *args, "--events")
        if hello["driver"] != "demo" or hello["version"] != 1 or len(hello["capabilities"]) != 6:
            raise RuntimeError("Unexpected VDP handshake")

    def power(self, value, revision):
        cell = self.run("graph", "read", "demo/lamp", "power")
        if cell["value"] is not value or cell["revision"] != revision:
            raise RuntimeError(f"Unexpected lamp state: {cell}")
        print(f"demo/lamp power = {json.dumps(value)} (revision {revision})")


@contextmanager
def session():
    with tempfile.TemporaryDirectory(prefix="voodoo-example-") as folder:
        v = Session(Path(folder).resolve())
        try:
            yield v
        finally:
            v.run("sidecar", "stop", "--json")
