"""VDP stdio driver. Blender receives one private pipe, never VDP credentials."""

import json
import os
import subprocess
import sys
import tempfile
from multiprocessing import Pipe
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
sys.path.insert(0, str(HERE.parents[2] / "sdk/vdp/python"))
from properties import METHODS
from vdp import LIMIT, Fault, serve


def launch(exe, mode, background):
    """Only a new factory scene can be targeted. No existing Blender process."""
    parent, child = Pipe()
    with child:
        handle = child.fileno()
        env = {
            k: v for k, v in os.environ.items() if not k.upper().startswith(("VOODOO_", "BLENDER_", "PYTHON"))
        }
        # The window can outlive the driver. Give its session recovery file a
        # separate directory so it cannot replace Blender's own quit.blend.
        recovery = Path.cwd() if background else Path(tempfile.mkdtemp(prefix="voodoo-rift-"))
        for key in ("TMP", "TEMP", "TMPDIR"):
            env[key] = str(recovery)
        env["BLENDER_USER_RESOURCES"] = str(recovery / "factory")
        env["BLENDER_USER_CONFIG"] = str(recovery / "factory/config")
        args = [exe, "--factory-startup", "--disable-autoexec", "--offline-mode"]
        if background:
            args.append("--background")
        args += ["--python-exit-code", "1", "--python", str(HERE / "live.py"), "--", str(handle), mode]
        options = {}
        if os.name == "nt":
            os.set_handle_inheritable(handle, True)
            startup = subprocess.STARTUPINFO()
            startup.lpAttributeList = {"handle_list": [handle]}
            options.update(startupinfo=startup, creationflags=subprocess.CREATE_NO_WINDOW)
        else:
            options["pass_fds"] = (handle,)
        try:
            process = subprocess.Popen(
                args,
                env=env,
                stdin=subprocess.DEVNULL,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                close_fds=True,
                cwd=Path(exe).parent,
                **options,
            )
        except BaseException:
            parent.close()
            raise
    return process, parent


class Bridge:
    def __init__(self, exe, mode, background):
        self.exe, self.mode, self.background = exe, mode, background
        self.pipe = None
        self.ready = False

    def handle(self, method, params):
        if method not in METHODS:
            raise Fault(-32601, "unknown method")
        if self.pipe is None:
            self.process, self.pipe = launch(self.exe, self.mode, self.background)
            if method == "graph.query":
                return []
        # The SDK handshake and queries stay responsive during GPU startup.
        if not self.ready:
            if not self.pipe.poll(0.1):
                if self.process.poll() is not None:
                    raise Fault(-32000, "Blender exited during launch")
                if method == "graph.query":
                    return []
                raise Fault(-32000, "wait for Blender to load")
            if self.pipe.recv_bytes(128) != b"ready":
                raise Fault(-32000, "Blender did not start")
            self.ready = True
        return self.exchange(method, params)

    def exchange(self, method, params):
        # JSON only. Never deserialize Python objects from a connection.
        payload = json.dumps([method, params], separators=(",", ":"), allow_nan=False).encode()
        if len(payload) > LIMIT:
            raise Fault(-32602, "message too large")
        self.pipe.send_bytes(payload)
        if not self.pipe.poll(4):
            self.pipe.close()
            raise TimeoutError("Blender stopped responding")
        data = json.loads(self.pipe.recv_bytes(LIMIT))
        if "error" in data:
            raise Fault(data["code"], data["error"])
        return data["result"]

    def close(self):
        if self.pipe is None:
            return
        try:
            if self.ready and not self.pipe.closed and self.process.poll() is None:
                self.exchange("close", {})
        finally:
            self.pipe.close()
            if self.background:
                self.process.wait(timeout=3)


if __name__ == "__main__":
    if (
        len(sys.argv) != 4
        or sys.argv[2] not in ("city", "selection")
        or sys.argv[3] not in ("background", "window")
        or not Path(sys.argv[1]).is_absolute()
    ):
        sys.exit("usage: driver.py ABSOLUTE_BLENDER_PATH city|selection background|window")
    bridge = Bridge(sys.argv[1], sys.argv[2], sys.argv[3] == "background")
    serve("blender", METHODS, bridge.handle, bridge.close)
