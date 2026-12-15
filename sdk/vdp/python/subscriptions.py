"""Synchronous VDP v1 subscriptions. The driver supplies selector matching."""
from vdp import Fault, emit


class Subscriptions:
    methods = ("state.subscribe", "state.unsubscribe")

    def __init__(self, matches):
        self.matches = matches
        self.active = {}
        self.sequence = 0

    def handle(self, method, params):
        key = params.get("id")
        if type(key) is not str or not 0 < len(key.encode()) <= 128:
            raise Fault(-32602, "invalid subscription ID")
        if method == "state.unsubscribe":
            if len(params) != 1 or key not in self.active:
                raise Fault(-32602, "unknown subscription")
            del self.active[key]
            return {}
        if method != "state.subscribe":
            raise Fault(-32601, "unsupported method")
        spec = params.get("filter")
        if (len(params) != 2 or type(spec) is not dict or key in self.active or len(self.active) >= 64 or
                spec.keys() - {"selector", "topics", "cells"} or type(spec.get("selector")) is not dict):
            raise Fault(-32602, "invalid subscription")
        topics, cells = spec.get("topics", []), spec.get("cells", [])
        if (type(topics) is not list or any(type(t) is not str or not t for t in topics) or
                type(cells) is not list or any(type(c) is not dict or c.keys() != {"node", "name"} or
                any(type(v) is not str or not v for v in c.values()) for c in cells)):
            raise Fault(-32602, "invalid filter")
        self.active[key] = spec
        return {}

    def publish(self, topic, node, cell, data):
        self.sequence += 1
        event = dict(sequence=self.sequence, topic=topic, node=node, cell=cell, data=data)
        for key, spec in self.active.items():
            if spec.get("topics") and not any(
                    t == topic or t.endswith("*") and topic.startswith(t[:-1]) for t in spec["topics"]):
                continue
            if spec.get("cells") and {"node": node, "name": cell} not in spec["cells"]:
                continue
            if self.matches(spec["selector"], node):
                emit(key, event)

    def close(self):
        self.active.clear()
