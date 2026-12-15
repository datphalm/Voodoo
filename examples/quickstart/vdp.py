"""Run the same graph operations against the three VDP implementations."""
import argparse

from common import session

parser = argparse.ArgumentParser(description=__doc__)
parser.add_argument("language", nargs="?", choices=["go", "python", "typescript", "all"], default="all")
language = parser.parse_args().language
with session() as v:
    for driver in (["go", "python", "typescript"] if language == "all" else [language]):
        print(f"Testing {driver}")
        v.connect(driver)
        nodes = v.run("graph", "query", "switch[kind=vdp]")
        if [node["id"] for node in nodes] != ["demo/lamp"]:
            raise RuntimeError("Expected exactly one lamp")
        v.power(False, 0)
        v.run("graph", "write", "demo/lamp", "power", "--value", "true", "--expected", "0")
        v.power(True, 1)
        v.run("vdp", "disconnect", "demo")
