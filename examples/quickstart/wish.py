"""Compile and verify a reversible lamp rule."""
from common import HERE, session

with session() as v:
    v.connect()
    v.power(False, 0)
    bundle = v.dir / "lamp-on"
    v.run("wish", "compile", HERE / "lamp.json", "--out", bundle)
    print((bundle / "mod.toml").read_text(encoding="utf-8"))
    if v.run("wish", "verify", bundle) != {"verified": True}:
        raise RuntimeError("Wish verification failed")
    # Verification does the write and rolls it back. Each advances the revision.
    v.power(False, 2)
    v.run("vdp", "disconnect", "demo")
