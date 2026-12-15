"""Split every header and exercise cleanup after an unserializable reply."""
from pathlib import Path
from types import SimpleNamespace
import sys

sys.path.insert(0, str(Path(__file__).resolve().parents[2] / "python"))
import vdp

reader = SimpleNamespace(read=lambda n: sys.stdin.buffer.read(min(n, 2)))
writer = SimpleNamespace(write=lambda b: sys.stdout.buffer.write(b[:3]), flush=sys.stdout.buffer.flush)
vdp.sys = SimpleNamespace(stdin=SimpleNamespace(buffer=reader), stdout=SimpleNamespace(buffer=writer))
restored = []
broken = failed = False


def handle(method, params):
    global broken
    if method == "state.unsubscribe":
        return {}
    if method == "state.subscribe":
        vdp.emit(params["id"], {"sequence": 1, "topic": "sample"})
        return {}
    broken = True
    return object()


try:
    vdp.serve("demo", ["state.subscribe", "state.unsubscribe", "graph.query"], handle, lambda: restored.append(True))
except SystemExit as error:
    failed = True
    assert error.code == 1
assert restored == [True] and failed == broken
