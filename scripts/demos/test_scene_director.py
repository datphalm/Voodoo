"""Offline checks for Scene Director. No desktop app or network download."""

import hashlib
import http.client
import io
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch
from urllib.parse import urlsplit

import scene_director as demo


class SceneDirectorTest(unittest.TestCase):
    def test_pins(self):
        self.assertIn(demo.EXAMPLE, demo.FILES)
        for name, digest in demo.FILES.items():
            self.assertFalse(name.startswith("/"))
            self.assertNotIn("..", Path(name).parts)
            self.assertRegex(digest, "^[a-f0-9]{64}$")
        self.assertTrue(demo.UPSTREAM.endswith("/r187/"))

    def test_verify_download_and_cache(self):
        data = b"example"
        hashes = {"examples/home.html": hashlib.sha256(data).hexdigest()}
        with tempfile.TemporaryDirectory() as tmp, patch.object(demo, "FILES", hashes):
            cache = Path(tmp)
            with patch.object(demo.urllib.request, "urlopen") as request:
                with self.assertRaisesRegex(ValueError, "missing"):
                    demo.fetch(cache, offline=True)
                request.assert_not_called()
                request.return_value = io.BytesIO(b"corrupt")
                with self.assertRaisesRegex(ValueError, "Unexpected"):
                    demo.fetch(cache)
                self.assertFalse((cache / "examples/home.html").exists())
                request.return_value = io.BytesIO(data)
                self.assertEqual(demo.fetch(cache), {"/examples/home.html": data})
                request.reset_mock()
                self.assertEqual(demo.fetch(cache, offline=True), {"/examples/home.html": data})
                (cache / "examples/home.html").write_bytes(b"changed")
                with self.assertRaisesRegex(ValueError, "Unexpected"):
                    demo.fetch(cache)
                request.assert_not_called()

    def test_only_the_locked_renderer_is_served(self):
        assets = demo.mod_assets()
        self.assertEqual(list(assets), ["/voodoo/particles.js"])
        with tempfile.TemporaryDirectory() as tmp, patch.object(demo, "MOD", Path(tmp)):
            (demo.MOD / "particles.js").write_bytes(b"wrong bytes")
            (demo.MOD / "voodoo.lock").write_text('{"files":{"particles.js":"bad"}}', encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "does not match"):
                demo.mod_assets()

    def test_server_has_no_directory_listing_or_fallback(self):
        assets = {"/examples/LittlestTokyo.glb": b"model", "/decoder.wasm": b"binary"}
        with demo.serve(assets) as (url, ready):
            target = urlsplit(url)
            self.assertEqual(target.hostname, "127.0.0.1")
            self.assertEqual(target.path, "/" + demo.EXAMPLE)

            def get(path, headers=None):
                conn = http.client.HTTPConnection(target.hostname, target.port, timeout=3)
                try:
                    conn.request("GET", path, headers=headers or {})
                    response = conn.getresponse()
                    return response.status, response.getheader("Content-Type"), response.read()
                finally:
                    conn.close()

            for name in ("/", "/examples/", "/../README.md", "/decoder.wasm?extra", "/other"):
                self.assertEqual(get(name)[0], 404)
            self.assertEqual(get("/decoder.wasm", {"Host": "example.org"})[0], 404)
            self.assertEqual(get("/decoder.wasm"), (200, "application/wasm", b"binary"))
            self.assertFalse(ready.is_set())
            self.assertEqual(get("/examples/LittlestTokyo.glb")[2], b"model")
            self.assertTrue(ready.wait(1))

    def test_one_editor_and_one_disposable_tab_only(self):
        node = {"id": "uia/42.8", "role": "document"}
        self.assertEqual(demo.pick_node([node]), node["id"])
        for nodes in ([], [node, node], [dict(node, role="button")], [dict(node, id="other")]):
            with self.assertRaises(ValueError):
                demo.pick_node(nodes)
        with tempfile.TemporaryDirectory() as tmp:
            profile = Path(tmp)
            tab = {"id": "one", "url": "http://127.0.0.1:123/test"}
            valid = dict(targets=[tab], isolated=True, userDataDir=str(profile / "chrome"))
            self.assertEqual(demo.select_tab(valid, tab["url"], profile), "one")
            for invalid in (dict(reused=True), dict(isolated=False), dict(targets=[tab, tab]),
                            dict(targets=[]), dict(userDataDir=str(profile.parent))):
                with self.assertRaises(ValueError):
                    demo.select_tab(valid | invalid, tab["url"], profile)


if __name__ == "__main__":
    unittest.main()
