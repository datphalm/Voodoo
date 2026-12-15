"""One synchronous VDP v1 session on binary stdin/stdout."""
import hmac
import json
import os
import re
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


def _integer(source):
    # int("-0") would let a signed token pass as an unsigned revision.
    # Preserve its sign. It remains legal as a signed request ID.
    return -0.0 if source == "-0" else int(source)


def _raw_id(source):
    # The complete object has already been validated. Walk only its top-level
    # members to retain the original escapes and the spelling of numeric IDs.
    decoder = json.JSONDecoder()
    end = source.index("{") + 1
    while True:
        name, end = decoder.raw_decode(source, source.index('"', end))
        start = source.index(":", end) + 1
        while source[start] in " \t\r\n":
            start += 1
        _, end = decoder.raw_decode(source, start)
        if name == "id":
            return source[start:end]


def _exact(n, *, allow_eof=False):
    data = bytearray()
    while len(data) < n:
        chunk = sys.stdin.buffer.read(n - len(data))
        if not chunk:
            if allow_eof and not data:
                return None
            raise EOFError
        data.extend(chunk)
    return data


def _read():
    header = _exact(4, allow_eof=True)
    if header is None:
        return None
    size, = struct.unpack("<I", header)
    if not 0 < size <= LIMIT:
        raise ValueError("invalid length")
    source = _exact(size).decode("utf-8")
    req = json.loads(source, object_pairs_hook=_object, parse_constant=_invalid, parse_int=_integer)
    if "\\ud" in source or "\\uD" in source:
        # Python accepts unpaired surrogate escapes. Never dispatch them.
        json.dumps(req, ensure_ascii=False).encode()
    if type(req) is not dict or req.keys() != {"jsonrpc", "method", "params", "id"}:
        raise ValueError("invalid request")
    method, key = req["method"], req["id"]
    raw = _raw_id(source)
    if (req["jsonrpc"] != "2.0" or type(req["params"]) is not dict or
            type(method) is not str or not 0 < len(method.encode()) <= 128 or method != method.strip() or
            len(raw.encode()) > 128 or
            not (type(key) is int and -(1 << 63) <= key < 1 << 63 or type(key) is str or raw == "-0")):
        raise ValueError("invalid request")
    req["id"] = raw
    return req


def _send(*, id=None, **fields):
    payload = json.dumps(dict(jsonrpc="2.0", **fields), ensure_ascii=False,
                         allow_nan=False, separators=(",", ":")).encode()
    if id is not None:
        payload = payload[:-1] + b',"id":' + id.encode() + b'}'
    if len(payload) > LIMIT:
        raise ValueError("reply too large")
    data = memoryview(struct.pack("<I", len(payload)) + payload)
    while data:
        n = sys.stdout.buffer.write(data)
        if not n:
            raise OSError("short write")
        data = data[n:]
    sys.stdout.buffer.flush()


def emit(subscription, event):
    if not isinstance(subscription, str) or not 0 < len(subscription.encode()) <= 128:
        raise Fault(-32602, "invalid subscription")
    try:
        _send(method="event.emit", params={"subscription": subscription, "event": event})
    except (TypeError, ValueError, RecursionError):
        raise OSError("invalid event") from None


def serve(name, methods, handle, restore):
    """Handle calls serially. Restore outstanding receipts on close or a broken stream."""
    methods = tuple(methods)
    if (not re.fullmatch(r"[A-Za-z0-9_.-]{1,128}", name) or name in (".", "..") or
            len(set(methods)) != len(methods) or
            any(not m or m.strip() != m or len(m.encode()) > 128 for m in methods) or
            ("state.subscribe" in methods) != ("state.unsubscribe" in methods)):
        raise ValueError("invalid driver or capabilities")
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
                if method == "state.write" and "expected" in p:
                    expected = p["expected"]
                    if type(expected) is not int or not 0 <= expected < 1 << 64:
                        raise Fault(-32602, "invalid parameters")
                if method == "vdp.close":
                    if p:
                        raise Fault(-32602, "invalid parameters")
                    ready = False
                    try:
                        restore()
                    except Exception:
                        raise Fault(-32000, "restore failed") from None
                    _send(id=key, result={})
                    return
                result = handle(method, p)
            except Fault as exc:
                _send(id=key, error={"code": exc.code, "message": str(exc) or "driver error"})
                if not ready:
                    raise SystemExit(1)
            except (OSError, EOFError):
                raise
            except Exception:
                # Do not put arbitrary exception text on the wire.
                _send(id=key, error={"code": -32000, "message": "driver error"})
            else:
                _send(id=key, result=result)
    except (EOFError, OSError, TypeError, ValueError, RecursionError):
        raise SystemExit(1) from None
    finally:
        if ready:
            try:
                restore()
            except Exception:
                raise SystemExit(1) from None
