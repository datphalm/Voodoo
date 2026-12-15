"""Record a loopback response. Replay it, trace one write and compare snapshots."""
from http.server import BaseHTTPRequestHandler, HTTPServer
import json
from threading import Thread
from urllib.request import ProxyHandler, build_opener

from common import session


class LampAPI(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/lamp":
            self.send_error(404)
            return
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(b'{"power":true}')


with session() as v:
    v.connect()
    tape = v.dir / "tape.json"
    with HTTPServer(("127.0.0.1", 0), LampAPI) as origin:
        thread = Thread(target=origin.serve_forever)
        thread.start()
        try:
            v.run("replay", "record", f"http://127.0.0.1:{origin.server_port}/lamp", "--out", tape)
        finally:
            origin.shutdown()
            thread.join()

    # The original server is now closed. Only the recorded tape can answer.
    url = v.run("replay", "serve", tape)["url"]
    with build_opener(ProxyHandler({})).open(url + "/lamp", timeout=5) as response:
        power = json.load(response)["power"]
    v.run("replay", "stop")
    if power is not True:
        raise RuntimeError("Unexpected replay response")

    scope = json.dumps({"cells": [{"node": "demo/lamp", "name": "power"}]})
    v.run("trace", "start")
    v.run("diff", "capture", "before", "--scope", scope)
    v.run("graph", "write", "demo/lamp", "power", "--value", json.dumps(power), "--expected", "0")
    v.run("diff", "capture", "after", "--scope", scope)
    delta = v.run("diff", "compare", "before", "after")
    trace = v.run("trace", "stop")
    if not any(e["topic"] == "graph.write" and e["node"] == "demo/lamp" for e in trace["events"]):
        raise RuntimeError("Missing graph.write in the trace")
    if not any(d["layer"] == "vdp" and d["before"] is False and d["after"] is True for d in delta):
        raise RuntimeError("Missing VDP change in the diff")
    print("Replayed GET /lamp. Traced graph.write. VDP diff showed false -> true.")
    v.power(True, 1)
    v.run("vdp", "disconnect", "demo")
