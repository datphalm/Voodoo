from vdp import Fault, serve

power, revision, undo = False, 0, []
cell = {"node": "lamp", "name": "power"}


def rollback():
    global power, revision
    _, power = undo.pop()
    revision += 1


def restore():
    while undo:
        rollback()


def handle(method, p):
    global power, revision
    state = dict(name="power", value=power, writable=True, revision=revision)
    if method == "graph.query":
        return [dict(id="lamp", provider="demo", kind="vdp", name="Lamp",
                     role="switch", cells=[state], revision=revision)]
    if method == "state.read":
        if p == cell:
            return state
    elif method == "state.write":
        expected = p.get("expected", revision)
        if (p.get("cell") == cell and type(p.get("value")) is bool and
                type(expected) is int and expected == revision and len(undo) < 4096):
            revision += 1
            undo.append((str(revision), power))
            power = p["value"]
            return dict(undoId=str(revision), value=power)
    elif method == "rollback":
        if undo and p.get("undoId") == undo[-1][0]:
            rollback()
            return dict(restored=True)
    else:
        raise Fault(-32601, "unsupported method")
    raise Fault(-32602, "invalid parameters")


serve("demo", ["graph.query", "state.read", "state.write", "rollback"], handle, restore)
