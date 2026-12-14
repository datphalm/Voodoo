"""Offline release checks. Run with python3 -B packaging/test_release.py."""

import hashlib
import json
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

import release


def checksum(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


class ReleaseTests(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="voodoo test ")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.dist = self.root / "dist"
        self.dist.mkdir()
        self.bin = self.root / "test bin"
        for target in release.PLATFORMS:
            for tool in release.TOOLS:
                name = tool + "-" + target + (".exe" if target.startswith("windows") else "")
                (self.dist / name).write_bytes(name.encode())
        (self.dist / release.NOTICES).write_bytes(b"notices")
        release.package("v2.3.4", self.dist)
        self.sums = self.dist / "SHA256SUMS"
        self.sums.write_bytes("".join(f"{checksum(p)}  {p.name}\n" for p in self.dist.glob("voodoo-*")).encode())

    def test_archives_and_manifests(self):
        before = {p: checksum(p) for p in self.dist.iterdir()}
        release.package("v2.3.4", self.dist)
        self.assertEqual(before, {p: checksum(p) for p in self.dist.iterdir()})
        with zipfile.ZipFile(self.dist / "package-manifests.zip") as package:
            self.assertEqual(len(package.namelist()), 5)
            for name in package.namelist():
                text = package.read(name).decode()
                self.assertNotIn("@", text)
                self.assertIn("2.3.4", text)
            scoop = json.loads(package.read("scoop/voodoo.json"))
            winget = package.read("winget/datphalm.voodoo.installer.yaml").decode()
            brew = package.read("homebrew/voodoo.rb").decode()
        bundle = self.dist / "voodoo-windows-amd64.zip"
        self.assertEqual(scoop["architecture"]["64bit"]["hash"], checksum(bundle))
        self.assertIn(checksum(bundle), winget)
        with zipfile.ZipFile(bundle) as archive:
            self.assertEqual(archive.namelist(), scoop["bin"] + [release.NOTICES])
            for tool in release.TOOLS:
                self.assertIn(f"RelativeFilePath: {tool}.exe", winget)
                self.assertEqual(archive.read(tool + ".exe"), f"{tool}-windows-amd64.exe".encode())
        for target in ("linux-amd64", "darwin-amd64", "darwin-arm64"):
            bundle = self.dist / f"voodoo-{target}.tar.gz"
            self.assertIn(checksum(bundle), brew)
            with tarfile.open(bundle) as archive:
                self.assertEqual(archive.getnames(), [*release.TOOLS, release.NOTICES])
                for tool in release.TOOLS:
                    self.assertEqual(archive.getmember(tool).mode, 0o755)
                    self.assertEqual(archive.extractfile(tool).read(), f"{tool}-{target}".encode())

    def test_invalid_inputs(self):
        for tag in ("../v1", "1.0.0", "v01.2.3", "v1.0.0\n", "v1.0.0-rc"):
            with self.assertRaises(ValueError):
                release.package(tag, self.dist)
        (self.dist / "voodoo-windows-amd64.exe").unlink()
        with self.assertRaises(ValueError):
            release.package("v2.3.4", self.dist)

if __name__ == "__main__":
    unittest.main(verbosity=2)
