"""Run the lamp over stdio. Pass --events to enable cancellable watches."""
import sys

import example
from subscriptions import Subscriptions
from vdp import serve


def main(argv):
    if argv not in ([], ["--events"]):
        raise SystemExit("usage: example_driver.py [--events]")
    if not argv:
        return serve("demo", example.methods, example.handle, example.restore)

    def matches(selector, node):
        return (node == "lamp" and selector.keys() <= {"provider", "kind", "css", "attributes"} and
                selector.get("provider", "") in ("", "demo") and selector.get("kind", "") in ("", "vdp") and
                selector.get("css", "") in ("", "*", "switch", "switch[kind=vdp]") and
                selector.get("attributes", {}) == {})

    watches = Subscriptions(matches)

    def dispatch(method, params):
        if method in watches.methods:
            return watches.handle(method, params)
        result = example.handle(method, params)
        if method in ("state.write", "rollback"):
            watches.publish("lamp.power", "lamp", "power", example.handle("state.read", example.cell))
        return result

    def close():
        watches.close()
        example.restore()

    serve("demo", [*example.methods, *watches.methods], dispatch, close)


if __name__ == "__main__":
    main(sys.argv[1:])
