import io
import json
import os
import struct
import unittest
from unittest.mock import Mock, patch

import example
import vdp
from subscriptions import Subscriptions


def frame(body):
    payload = body.encode("utf-8")
    return struct.pack("<I", len(payload)) + payload


def call(method, params, key=1):
    return frame(json.dumps(dict(jsonrpc="2.0", id=key, method=method, params=params)))


credentials = dict(VOODOO_VDP_SESSION="demo", VOODOO_VDP_TOKEN="0123456789abcdef")
hello = call("vdp.hello", dict(session="demo", token=credentials["VOODOO_VDP_TOKEN"], version=1))
close = call("vdp.close", {}, "bye")


class SessionTests(unittest.TestCase):
    def setUp(self):
        self.restore = Mock()
        self.handle = Mock(return_value={"ok": True})
        self.output = io.BytesIO()

    def run_session(self, wire):
        with patch.dict(os.environ, credentials), patch("sys.stdin", Mock(buffer=io.BytesIO(wire))), \
                patch("sys.stdout", Mock(buffer=self.output)):
            vdp.serve("demo", ["graph.query"], self.handle, self.restore)

    def replies(self):
        raw = io.BytesIO(self.output.getvalue())
        while header := raw.read(4):
            length, = struct.unpack("<I", header)
            data = raw.read(length)
            self.assertEqual(length, len(data))
            msg = json.loads(data)
            self.assertEqual(msg["jsonrpc"], "2.0")
            yield msg

    def test_fragmented_input(self):
        raw = hello + call("graph.query", {"attributes": {"ü": [True, None, 1]}}, "☀") + close

        class Fragmented(io.BytesIO):
            def read(self, n=-1):
                return super().read(min(n, 2))

        with patch.dict(os.environ, credentials), patch("sys.stdin", Mock(buffer=Fragmented(raw))), \
                patch("sys.stdout", Mock(buffer=self.output)):
            vdp.serve("demo", ["graph.query"], self.handle, self.restore)
        self.handle.assert_called_once_with("graph.query", {"attributes": {"ü": [True, None, 1]}})
        self.assertEqual([m["id"] for m in self.replies()], [1, "☀", "bye"])
        self.restore.assert_called_once_with()

    def test_invalid_auth(self):
        with self.assertRaises(SystemExit):
            self.run_session(hello.replace(b"abcdef", b"ABCDEF") + close)
        self.assertEqual(next(self.replies())["error"]["code"], -32001)
        self.assertNotIn(b"0123456789", self.output.getvalue())
        self.handle.assert_not_called()
        self.restore.assert_not_called()

    def test_configuration(self):
        for name, methods in (("..", []), ("test", ["a", "a"]), ("test", ["state.subscribe"]),
                              ("demo/demo", []), ("demo", ["灯" * 43])):
            with self.subTest(name=name, methods=methods), self.assertRaises(ValueError):
                vdp.serve(name, methods, self.handle, self.restore)

    def test_clean_eof(self):
        self.run_session(hello)
        self.restore.assert_called_once_with()
        self.assertEqual(len(list(self.replies())), 1)

    def test_broken_stream(self):
        for tail in (b"\0", b"\0" * 4, close[:-1], struct.pack("<I", vdp.LIMIT + 1),
                     frame('{"id":1,"id":2}'), frame("NaN")):
            with self.subTest(tail=tail):
                self.setUp()
                with self.assertRaises(SystemExit):
                    self.run_session(hello + tail)
                self.restore.assert_called_once_with()
                self.assertEqual(len(list(self.replies())), 1)

    def test_handler_faults(self):
        self.handle.side_effect = [vdp.Fault(-32602, "bad input"), RuntimeError("private"), {"ok": 1}]
        self.run_session(hello + call("graph.query", {}) * 3 + close)
        _, first, second, third, _ = self.replies()
        self.assertEqual([first["error"]["code"], second["error"]["code"]], [-32602, -32000])
        self.assertNotIn(b"private", self.output.getvalue())
        self.assertEqual(third["result"], {"ok": 1})

    def test_restore_failure(self):
        self.restore.side_effect = RuntimeError("private")
        with self.assertRaises(SystemExit):
            self.run_session(hello + close)
        self.restore.assert_called_once_with()
        self.assertEqual(list(self.replies())[-1]["error"]["code"], -32000)
        self.assertNotIn(b"private", self.output.getvalue())

    def test_invalid_output(self):
        for value in (float("inf"), object(), "x" * vdp.LIMIT):
            with self.subTest(kind=type(value)):
                self.setUp()
                self.handle.return_value = value
                with self.assertRaises(SystemExit):
                    self.run_session(hello + call("graph.query", {}))
                self.restore.assert_called_once_with()
                self.assertEqual(len(list(self.replies())), 1)

    def test_revision_precision(self):
        self.run_session(hello + call("state.write", {"expected": 2**64-1}) +
                         call("state.write", {"expected": 2**64}))
        self.handle.assert_called_once_with("state.write", {"expected": 2**64-1})
        self.assertEqual(list(self.replies())[-1]["error"]["code"], -32602)


class LampTests(unittest.TestCase):
    def test_lifo(self):
        self.addCleanup(example.restore)
        one, two = [example.handle("state.write", {"cell": example.cell, "value": v}) for v in (True, False)]
        with self.assertRaises(vdp.Fault):
            example.handle("rollback", {"undoId": one["undoId"]})
        example.handle("rollback", {"undoId": two["undoId"]})
        self.assertTrue(example.handle("state.read", example.cell)["value"])
        example.restore()
        self.assertFalse(example.handle("state.read", example.cell)["value"])

    @patch("subscriptions.emit")
    def test_independent_streams(self, send):
        watches = Subscriptions(lambda selector, node: node == "lamp")
        for key in ("a", "b"):
            watches.handle("state.subscribe", {"id": key, "filter": {"selector": {}, "topics": ["lamp.*"]}})
        watches.publish("other", "lamp", "power", {})
        watches.handle("state.unsubscribe", {"id": "a"})
        watches.publish("lamp.power", "lamp", "power", {"x": [1, 2]})
        watches.close()
        watches.publish("lamp.power", "lamp", "power", {})
        send.assert_called_once_with("b", dict(sequence=2, topic="lamp.power", node="lamp", cell="power",
                                               data={"x": [1, 2]}))


if __name__ == "__main__":
    unittest.main()
