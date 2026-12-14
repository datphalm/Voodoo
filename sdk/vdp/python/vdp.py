"""One synchronous VDP v1 session on binary stdin/stdout."""
import hmac
import json
import os
import struct
import sys

LIMIT = 1 << 20


class Fault(Exception):
    def __init__(self, code, message):
        super().__init__(message)
        self.code = code


def _object(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate field")
    return obj


def _invalid(_):
    raise ValueError("invalid number")


def _read():
    header = sys.stdin.buffer.read(4)
    if not header:
        return None
    if len(header) != 4:
        raise EOFError
    size, = struct.unpack("<I", header)
    if not 0 < size <= LIMIT:
        raise ValueError("invalid length")
    data = sys.stdin.buffer.read(size)
    if len(data) != size:
        raise EOFError
    req = json.loads(data.decode("utf-8"), object_pairs_hook=_object, parse_constant=_invalid)
    if type(req) is not dict or req.keys() != {"jsonrpc", "method", "params", "id"}:
        raise ValueError("invalid request")
    method, key = req["method"], req["id"]
    if (req["jsonrpc"] != "2.0" or type(req["params"]) is not dict or
            type(method) is not str or not 0 < len(method.encode()) <= 128 or method != method.strip() or
            not (type(key) is int and -(1 << 63) <= key < 1 << 63 or
                 type(key) is str and len(json.dumps(key, ensure_ascii=False).encode()) <= 128)):
        raise ValueError("invalid request")
    return req


def _send(**fields):
    payload = json.dumps(dict(jsonrpc="2.0", **fields), ensure_ascii=False,
                         allow_nan=False, separators=(",", ":")).encode()
    if len(payload) > LIMIT:
        raise ValueError("reply too large")
    sys.stdout.buffer.write(struct.pack("<I", len(payload)) + payload)
    sys.stdout.buffer.flush()


def emit(subscription, event):
    _send(method="event.emit", params={"subscription": subscription, "event": event})


def serve(name, methods, handle, restore):
    """Handle calls serially. Restore outstanding receipts on close or a broken stream."""
    session = os.getenv("VOODOO_VDP_SESSION", "")
    token = os.getenv("VOODOO_VDP_TOKEN", "")
    if (not 0 < len(session.encode()) <= 128 or not 16 <= len(token.encode()) <= 512 or
            any(c in session + token for c in "\r\n")):
        raise SystemExit("invalid session credentials")
    ready = False
    try:
        while True:
            req = _read()
            if req is None:
                if not ready:
                    raise EOFError
                return
            method, p, key = req["method"], req["params"], req["id"]
            if not ready:
                if (method != "vdp.hello" or len(p) != 3 or type(p.get("version")) is not int or
                        p["version"] != 1 or p.get("session") != session or type(p.get("token")) is not str or
                        not hmac.compare_digest(p["token"].encode(), token.encode())):
                    _send(id=key, error={"code": -32001, "message": "unauthorized session"})
                    raise SystemExit(1)
                ready = True
                caps = [{"name": m, "version": 1} for m in methods]
                _send(id=key, result={"version": 1, "driver": name, "capabilities": caps})
                continue
            try:
                if method == "vdp.close":
                    ready = False
                    restore()
                    _send(id=key, result={})
                    return
                result = handle(method, p)
            except Fault as exc:
                _send(id=key, error={"code": exc.code, "message": str(exc)})
                if not ready:
                    raise SystemExit(1)
            else:
                _send(id=key, result=result)
    except (EOFError, OSError, ValueError, RecursionError):
        raise SystemExit(1) from None
    finally:
        if ready:
            restore()
