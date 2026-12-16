"""Exercise the real Gravity audio and loopback paths without opening desktop windows."""

from array import array
from contextlib import closing
import hashlib
import http.client
import io
import json
from pathlib import Path
import runpy
import sys
import tempfile
import unittest
from unittest.mock import patch
from urllib.parse import urlsplit
import wave

import gravity
import gravity_audio as audio


class SoundTests(unittest.TestCase):
    def test_examples_round_trip(self):
        for sample, title in (("moon", "VOODOO"), ("earth", "XIN CHAO")):
            text = (gravity.ROOT / f"examples/gravity/{sample}.txt").read_text(encoding="ascii")
            self.assertEqual(audio.parse(text)[0], title)
            self.assertEqual(len(audio.parse(text)[1]), 36)
            data = audio.synthesize(text)
            self.assertEqual(data, audio.synthesize(text.replace("\n", "\r\n")))
            self.assertEqual(len(data), 71244)
            with wave.open(io.BytesIO(data)) as w:
                self.assertEqual(w.getparams()[:4], (1, 2, 8000, 35600))
                samples = array("h", w.readframes(w.getnframes()))
                if sys.byteorder != "little":
                    samples.byteswap()
                self.assertLessEqual(max(map(abs, samples)), 13500)
                self.assertGreater(max(samples), 1000)
                self.assertFalse(any(samples[:800]))
            self.assertNotEqual(data, audio.synthesize(text.replace(title, "HI")))

    def test_cell_and_caption_have_distinct_positions(self):
        text = "A\n" + " "*16 + "@\n" + "\n"*35
        levels = audio.levels(text)
        self.assertEqual(len(levels), 46)
        self.assertEqual(levels[0][16], 1.)
        self.assertEqual(sum(map(sum, levels[:39])), 1.)
        self.assertGreater(sum(map(sum, levels[39:])), 0)
        self.assertEqual(audio.levels(text.replace("A", "B"))[:39], levels[:39])
        self.assertEqual(audio.levels(text.replace("@", "."))[39:], levels[39:])
        empty = "\n"*37
        self.assertFalse(any(audio.synthesize(empty)[44:]))
        self.assertNotEqual(audio.synthesize(empty)[44:], audio.synthesize(text)[44:])

    def test_reject_invalid_sheet(self):
        for value in ("too long for this sheet\n", "bad#\n", "ß\n", "A\n" + "@" * 85,
                      "A\n\t", "A\nx", "A\n\n\n"):
            with self.subTest(value=value), self.assertRaises(ValueError):
                audio.parse(value + "\n"*36)

    def test_embedded_samples_match_checkout(self):
        namespace = runpy.run_path(str(gravity.ROOT / "site/gravity.py"))
        self.assertEqual(namespace["generate"](), (gravity.ROOT / "docs/gravity-signal.js").read_text("utf-8"))


class InputTests(unittest.TestCase):
    def test_local_input_and_cached_sample_do_not_download(self):
        with tempfile.TemporaryDirectory() as d, patch.object(gravity.urllib.request, "urlopen") as get:
            home = Path(d)
            path = home / "moon.jpg"
            with self.assertRaises(ValueError):
                gravity.image_bytes(None, "moon", home, True)
            path.write_bytes(b"\xff\xd8\xff1234")
            self.assertEqual(gravity.image_bytes(path, "moon", home, True), ("jpg", path.read_bytes()))
            with self.assertRaises(ValueError):
                gravity.image_bytes(None, "moon", home, False)
            digest = hashlib.sha256(path.read_bytes()).hexdigest()
            with patch.dict(gravity.NASA, {"moon": ("local", digest)}):
                self.assertEqual(gravity.image_bytes(None, "moon", home, True)[1], path.read_bytes())
            path.write_bytes(b"\x89PNG\r\n\x1a\n1234")
            self.assertEqual(gravity.image_bytes(path, "earth", home, False)[0], "png")
            path.write_bytes(b"<html>not a photo")
            with self.assertRaises(ValueError):
                gravity.image_bytes(path, "moon", home, False)
            get.assert_not_called()

    def test_loopback_serves_current_revision_and_one_transfer(self):
        exchange = gravity.Exchange()
        tag = "abc1"*756
        with gravity.serve("jpg", b"photo", exchange) as (origin, url):
            def request(path, body=None, headers=None):
                with closing(http.client.HTTPConnection(urlsplit(origin).netloc, timeout=3)) as client:
                    client.request("GET" if body is None else "POST", path, body, headers or {})
                    response = client.getresponse()
                    return response.status, response.read(), response.getheader("X-Revision")
            self.assertEqual(request(urlsplit(url).path), (200, b"photo", "0"))
            self.assertEqual(request("/gravity/spectrum.js")[1], (gravity.MOD / "spectrum.js").read_bytes())
            self.assertEqual(request("/")[0], 404)
            self.assertEqual(request("/gravity/signal.wav?after=0")[0], 204)
            exchange.publish(b"first")
            self.assertEqual(request("/gravity/signal.wav?after=0"), (200, b"first", "1"))
            self.assertEqual(request("/gravity/signal.wav?after=1")[0], 204)
            exchange.publish(b"second")
            self.assertEqual(request("/gravity/signal.wav?after=1"), (200, b"second", "2"))
            headers = {"Origin": origin, "Content-Type": "application/json"}
            body = json.dumps(dict(source=[0, 5, 22, 11], values=tag, reduced=True))
            self.assertEqual(request("/gravity/transfer", body)[0], 403)
            self.assertEqual(request("/gravity/transfer", "{}", headers)[0], 400)
            self.assertTrue(exchange.transfer.empty())
            exchange.go.set()
            self.assertEqual(request("/gravity/transfer", body, headers)[0], 200)
            self.assertEqual(exchange.transfer.get_nowait()["values"], tag)
            self.assertEqual(request("/gravity/transfer", body, headers)[0], 409)

    def test_shape_validation(self):
        for rect in ([False, 2, 11, 3], [1, 0, 43], [0, 0, -1, 3], [1, 2, float("nan"), 3]):
            with self.assertRaises(ValueError):
                gravity.box(rect)
        for bad in ("0"*3023, "0"*3025, "z"*3024, None):
            with self.assertRaises(ValueError):
                gravity.check_transfer({"source":[0,0,10,10],"values":bad,"reduced":False})

    def test_graph_transfer_uses_only_the_expected_cells(self):
        values = "0123456789abcdef"*189
        writes = []
        def graph(*args):
            self.assertEqual(args[-5:], ("--app", "code", "--isolated", "--tab", "workbench.html"))
            if args[1] == "write":
                self.assertEqual(args[3], "text")
                self.assertEqual(args[6:8], ("--expected", "13"))
                writes.append(json.loads(args[5]))
                return
            group = args[2][1:]
            fields = [json.dumps([" "*5]*9)]*4 + ["[11,22,33,44]"]
            return [dict(attributes={"id": f"{group}-{n}"}, revision=13, id=str(n),
                         cells=[dict(name="text", value=fields[n])])
                    for n in reversed(range(4 if group.endswith("in") else 5))]
        lines, box = gravity.convert(graph, values)
        self.assertEqual("".join(writes), values)
        self.assertEqual(len(lines), 36)
        self.assertEqual(box, [11,22,33,44])
        with self.assertRaises(RuntimeError):
            gravity.convert(lambda *a: [], values)


if __name__ == "__main__":
    unittest.main()
