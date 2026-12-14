"""Offline release and installer checks. Run with python3 -B packaging/test_release.py."""

import hashlib
import json
import os
import shutil
import subprocess
import tarfile
import tempfile
import unittest
import zipfile
from pathlib import Path

import release


def checksum(path):
    return hashlib.sha256(path.read_bytes()).hexdigest()


def unix(path):
    value = path.as_posix()
    return "/" + value[0].lower() + value[2:] if os.name == "nt" else value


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
        for script in ("install.sh", "install.ps1"):
            shutil.copyfile(release.HERE.parent / "scripts" / script, self.dist / script)
        self.sums = self.dist / "SHA256SUMS"
        # GNU sha256sum can emit either a space (text) or '*' (binary).
        lines = [f"{checksum(p)} {'*' if p.suffix in ('.zip', '.gz') else ' '}{p.name}\n"
                 for p in self.dist.glob("voodoo-*")]
        self.sums.write_bytes("".join(lines).encode())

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
                if name.startswith("winget/"):
                    self.assertTrue(text.startswith("# yaml-language-server: $schema="))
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

    @unittest.skipUnless(os.name == "nt", "requires Windows")
    def test_powershell(self):
        shells = [name for name in ("powershell", "pwsh") if shutil.which(name)]
        self.assertTrue(shells, "PowerShell is required on Windows")
        for shell in shells:
            with self.subTest(shell=shell):
                dest = self.root / shell
                shutil.copytree(self.dist, dest)
                subprocess.run([shell, "-NoProfile", "-NonInteractive", "-File",
                                release.HERE / "test_install.ps1", dest, self.root / (shell + " bin")],
                               check=True, timeout=120, cwd=self.root)

    def shell_runner(self):
        if os.name == "nt":
            sh = Path(os.environ["ProgramFiles"]) / "Git/bin/bash.exe"
            if not sh.exists():
                self.skipTest("Git Bash not installed")
        else:
            sh = "/bin/sh"
        commands = self.root / "commands"
        commands.mkdir()
        uname = commands / "uname"
        uname.write_bytes(b'#!/bin/sh\ncase "$1" in -s) echo "$SYSTEM";; -m) echo "$MACHINE";; esac\n')
        uname.chmod(0o755)

        def run(*args, platform="Linux/x86_64", success=True, interrupt=""):
            system, machine = platform.split("/")
            cmd = [sh, "-c", 'PATH="$1:$PATH"; shift; exec sh "$@"', "smoke",
                   unix(commands), unix(self.dist / "install.sh"), "--bin-dir", unix(self.bin), *args]
            result = subprocess.run(cmd, capture_output=True, text=True, timeout=60,
                                    env=dict(os.environ, SYSTEM=system, MACHINE=machine, INTERRUPT=interrupt))
            self.assertEqual(result.returncode == 0, success, result.stdout + result.stderr)
            return result.stdout + result.stderr

        return commands, run

    def test_interrupted_install(self):
        commands, run = self.shell_runner()
        # Signal only the test installer, after the filesystem operation and
        # before the mock command returns to the shell.
        for tool in ("mv", "ln"):
            mock = commands / tool
            mock.write_bytes(f'#!/bin/sh\nset -eu\n/bin/{tool} "$@"\n'.encode() + b"""
case "$INTERRUPT:$2" in
    mv:.voodoo-install.lock/old/voodoo-driver-android|ln:./voodoo-driver-android)
        echo "interrupting $INTERRUPT" >&2
        kill -TERM "$PPID" ;;
    replace:./voodoo-driver-android)
        rm ./voodoo
        printf replacement > ./voodoo
        exit 1 ;;
esac
""")
            mock.chmod(0o755)
        local = ("--from", unix(self.dist))
        self.assertIn("interrupting ln", run(*local, success=False, interrupt="ln"))
        self.assertEqual(list(self.bin.iterdir()), [])
        run(*local)
        original = {p: p.read_bytes() for p in self.bin.iterdir()}
        for operation in ("mv", "ln"):
            result = run(*local, platform="Darwin/arm64", success=False, interrupt=operation)
            self.assertIn("interrupting " + operation, result)
            self.assertEqual({p: p.read_bytes() for p in self.bin.iterdir()}, original)
        result = run(*local, platform="Darwin/arm64", success=False, interrupt="replace")
        self.assertIn("Kept backups", result)
        cli = self.bin / "voodoo"
        self.assertEqual(cli.read_bytes(), b"replacement")
        self.assertEqual((self.bin / ".voodoo-install.lock/old/voodoo").read_bytes(), original.pop(cli))
        for name, data in original.items():
            self.assertEqual(name.read_bytes(), data)

    def test_shell(self):
        _, run = self.shell_runner()
        for platform, target in (("Darwin/x86_64", "darwin-amd64"), ("Darwin/arm64", "darwin-arm64"),
                                 ("Linux/x86_64", "linux-amd64")):
            self.assertIn(f"/v2.3.4/voodoo-{target}.tar.gz",
                          run("--version", "2.3.4", "--dry-run", platform=platform))
        run("--dry-run", platform="Linux/arm64", success=False)
        run("--version", "../bad", "--dry-run", success=False)
        self.assertFalse(self.bin.exists())
        local = ("--from", unix(self.dist))
        run(*local)
        run(*local)
        cli = self.bin / "voodoo"
        self.assertEqual(cli.read_bytes(), b"voodoo-linux-amd64")
        # A modified file must survive an uninstall, including the rollback of
        # files already moved aside before the receipt comparison.
        cli.write_bytes(b"local changes")
        self.assertIn("installed files changed", run("--uninstall", success=False))
        self.assertEqual(cli.read_bytes(), b"local changes")
        cli.write_bytes(b"voodoo-linux-amd64")
        if os.name != "nt":
            cli.unlink()
            cli.symlink_to(self.dist / "voodoo-linux-amd64")
            self.assertIn("symlink", run("--uninstall", success=False))
            cli.unlink()
            cli.write_bytes(b"voodoo-linux-amd64")
        hashes = self.sums.read_bytes()
        bad_raw = hashes.replace(checksum(self.dist / "voodoo-linux-amd64").encode(), b"0" * 64)
        self.sums.write_bytes(bad_raw)
        self.assertIn("SHA256 mismatch for voodoo-linux-amd64", run(*local, success=False))
        self.sums.write_bytes(hashes + hashes)
        self.assertIn("ambiguous checksum", run(*local, success=False))
        self.sums.write_bytes(hashes)
        archive = self.dist / "voodoo-linux-amd64.tar.gz"
        with archive.open("ab") as f:
            f.write(b"corrupt")
        self.assertIn("SHA256 mismatch", run(*local, success=False))
        self.assertEqual(cli.read_bytes(), b"voodoo-linux-amd64")
        mine = self.bin / "mine"
        mine.write_bytes(b"preserve")
        run("--uninstall")
        run("--uninstall")
        self.assertEqual(list(self.bin.iterdir()), [mine])
        cli.write_bytes(b"unmanaged")
        run(*local, success=False)
        run("--uninstall", success=False)
        self.assertEqual(cli.read_bytes(), b"unmanaged")


if __name__ == "__main__":
    unittest.main(verbosity=2)
