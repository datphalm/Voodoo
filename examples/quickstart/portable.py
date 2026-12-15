"""Record one Python driver write, then replay and undo it on a Go driver."""
import json

from common import session


with session() as v:
    # These drivers are independent processes. Both expose the same VDP node.
    v.connect("python")
    print("1. Record on Python")
    v.power(False, 0)
    v.run("trace", "start")
    v.run("graph", "write", "demo/lamp", "power", "--value", "true", "--expected", "0")
    trace = v.run("trace", "stop")
    v.power(True, 1)
    v.run("vdp", "disconnect", "demo")

    # Notifications can precede the action. Use the replay hint, not a fixed ID.
    hints = [h for h in trace.get("hints", []) if h["action"] == "graph.write"
             and h.get("name") == "power" and h.get("value") is True]
    if len(hints) != 1 or trace["dropped"]:
        raise RuntimeError("Expected one recorded power write and a complete trace")
    path = v.dir / "trace.json"
    path.write_text(json.dumps(trace), encoding="utf-8")
    bundle = v.dir / "replay"
    print("\n2. Compile the recorded action with the driver disconnected")
    v.run("wish", "compile", "--from-trace", path, "--event", str(hints[0]["event"]), "--out", bundle)
    receipt = v.run("verify", bundle)
    print((bundle / "mod.toml").read_text(encoding="utf-8"))
    print("Verified voodoo.lock, SHA-256", receipt["sha256"])

    print("\n3. Replay on Go and check rollback")
    v.connect("go")
    v.power(False, 0)
    # Unlike offline verify, wish verify executes the write and checks rollback.
    if v.run("wish", "verify", bundle) != {"verified": True}:
        raise RuntimeError("The Go driver did not verify the recorded action")
    v.power(False, 2)
    v.run("vdp", "disconnect", "demo")
    print("Python -> locked mod -> Go. Write and rollback verified.")
