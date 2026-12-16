"""Offline release and installer checks. Run with python3 -B packaging/test_release.py."""

import hashlib
import json
import os
import re
import secrets
import shutil
import struct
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


def read_winget(data):
    """Parse only the emitted YAML subset (scalars and lists of flat maps)."""
    top, group = {}, None
    for line in data.decode("utf-8").splitlines():
        if not line or line.startswith("#"):
            continue
        match = re.fullmatch(r"(  - |    )?([A-Za-z][A-Za-z0-9]*):(?: (.+))?", line)
        if not match:
            raise ValueError(f"invalid Winget line: {line}")
        prefix, key, value = match.groups()
        if prefix is None:
            row, group = top, None
        elif group is not None and value is not None:
            if prefix == "  - ":
                group.append({})
            if not group:
                raise ValueError("expected list item")
            row = group[-1]
        else:
            raise ValueError("unexpected indentation")
        if key in row:
            raise ValueError(f"duplicate Winget key: {key}")
        if value is None:
            group = row[key] = []
        elif value.startswith('"'):
            row[key] = json.loads(value)
        elif re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9 .:/_-]*", value) and ": " not in value:
            row[key] = value
        else:
            raise ValueError(f"unexpected Winget scalar: {value}")
    return top


class ReleaseTests(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        # One real cross-build, independent mutable distributions per test.
        temp = tempfile.TemporaryDirectory(prefix="voodoo release ")
        cls.addClassCleanup(temp.cleanup)
        cls.built = Path(temp.name) / "dist"
        release.build(cls.built)
        release.package("v2.3.4", cls.built)

    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="voodoo test ")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name)
        self.dist = self.root / "dist"
        shutil.copytree(self.built, self.dist)
        self.bin = self.root / "test bin"
        self.sums = self.dist / "SHA256SUMS"
        # GNU sha256sum can emit either a space (text) or '*' (binary).
        lines = [f"{checksum(p)} {'*' if p.suffix in ('.zip', '.gz') else ' '}{p.name}\n"
                 for p in self.dist.glob("voodoo-*")]
        self.sums.write_bytes("".join(lines).encode())

    def test_archives_and_manifests(self):
        self.assertEqual(set(release.TOOLS), {"voodoo", "voodoo-driver-android", "voodoo-driver-audio",
                                             "voodoo-driver-fsclip", "voodoo-driver-sysmon", "voodoo-driver-native",
                                             "voodoo-driver-gfx", "voodoo-driver-vm", "voodoo-driver-net"})
        self.assertEqual(len(self.sums.read_text().splitlines()), 40)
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
            self.assertEqual(archive.namelist(), scoop["bin"] + [release.NOTICES, release.LICENSE])
            self.assertEqual(archive.read(release.LICENSE), (release.HERE.parent / "LICENSE").read_bytes())
            for tool in release.TOOLS:
                self.assertIn(f"RelativeFilePath: {tool}.exe", winget)
                self.assertIn(f"PortableCommandAlias: {tool}\n", winget)
                self.assertIn(f'"{tool}"', brew)
                actual = archive.read(tool + ".exe")
                self.assertEqual(actual[:2], b"MZ")
                self.assertEqual(actual, (self.dist / f"{tool}-windows-amd64.exe").read_bytes())
            self.assertEqual(archive.read(release.NOTICES), (self.dist / release.NOTICES).read_bytes())
        for target in ("linux-amd64", "darwin-amd64", "darwin-arm64"):
            bundle = self.dist / f"voodoo-{target}.tar.gz"
            self.assertIn(checksum(bundle), brew)
            with tarfile.open(bundle) as archive:
                self.assertEqual(archive.getnames(), [*release.TOOLS, release.NOTICES, release.LICENSE])
                self.assertEqual(archive.getmember(release.LICENSE).mode, 0o644)
                self.assertEqual(archive.extractfile(release.LICENSE).read(), (release.HERE.parent / "LICENSE").read_bytes())
                for tool in release.TOOLS:
                    self.assertEqual(archive.getmember(tool).mode, 0o755)
                    actual = archive.extractfile(tool).read()
                    self.assertEqual(actual, (self.dist / f"{tool}-{target}").read_bytes())
                    if target == "linux-amd64":
                        self.assertEqual(actual[:5], b"\x7fELF\x02")
                        self.assertEqual(actual[18:20], b"\x3e\x00")
                    else:
                        cpu = 0x01000007 if target == "darwin-amd64" else 0x0100000c
                        self.assertEqual(struct.unpack_from("<II", actual), (0xfeedfacf, cpu))
                self.assertEqual(archive.extractfile(release.NOTICES).read(), (self.dist / release.NOTICES).read_bytes())

    def test_installed_commands(self):
        """Probe the host-native install through actual CLI and VDP stdio, without opening a target."""
        suffix = ".exe" if os.name == "nt" else ""
        if os.name == "nt":
            installer = ["powershell.exe", "-NoProfile", "-NonInteractive", "-File",
                         self.dist / "install.ps1", "-BinDir", self.bin]
        else:
            installer = ["/bin/sh", self.dist / "install.sh", "--bin-dir", self.bin]
        subprocess.run([*installer, "--from", self.dist], check=True, timeout=120)
        self.addCleanup(subprocess.run, [*installer, "--uninstall"], check=True, timeout=60)
        self.assertEqual(json.loads(subprocess.check_output(
            [self.bin / ("voodoo" + suffix), "version", "--json"], timeout=15))["vdp"], 1)
        profile = self.root / "test profile"
        profile.mkdir()
        env = dict(os.environ, PATH=str(self.bin) + os.pathsep + os.environ["PATH"],
                   HOME=str(profile), XDG_CONFIG_HOME=str(profile), APPDATA=str(profile), LOCALAPPDATA=str(profile))
        env.pop("VOODOO_DRIVER_DIR", None)
        demo = json.loads(subprocess.check_output([self.bin / ("voodoo" + suffix), "demo", "--json"],
                                                 env=env, cwd=self.root, timeout=15))
        self.assertEqual(demo, dict(sampleMs=24, budgetMs=16, before=0, active=1, afterUndo=0))
        doctor = json.loads(subprocess.check_output([self.bin / ("voodoo" + suffix), "doctor", "--json"],
                                                    env=env, cwd=self.root, timeout=30))
        checks = {item["name"]: item for item in doctor["checks"]}
        for label in ["Install receipt", "PATH", *("VDP " + name.removeprefix("voodoo-driver-") for name in release.TOOLS[1:])]:
            self.assertEqual(checks[label]["status"], "ok", checks[label])
        self.assertIn("8 drivers", checks["Install receipt"]["detail"])
        self.assertEqual(list(profile.iterdir()), [])

        def frame(number, method, params):
            data = json.dumps(dict(jsonrpc="2.0", id=number, method=method, params=params)).encode()
            return struct.pack("<I", len(data)) + data

        token = secrets.token_hex(32)
        env = dict(os.environ, VOODOO_VDP_SESSION="distribution", VOODOO_VDP_TOKEN=token)
        hello = frame(1, "vdp.hello", dict(version=1, session="distribution", token=token))
        for name in release.TOOLS[1:]:
            with self.subTest(driver=name):
                exe = self.bin / (name + suffix)
                # Audio needs a working WASAPI device. Sysmon is Windows-only.
                if name == "voodoo-driver-audio" or (not suffix and name == "voodoo-driver-sysmon"):
                    usage = subprocess.check_output([exe, "--help"], stderr=subprocess.STDOUT, timeout=15)
                    self.assertIn(b"Usage", usage)
                    continue
                command = [exe]
                if name == "voodoo-driver-fsclip":
                    command.extend(["--path", self.sums])
                out = subprocess.check_output(command, input=hello + frame(2, "vdp.close", {}),
                                              cwd=self.root, env=env, timeout=15)
                n = struct.unpack_from("<I", out)[0]
                reply = json.loads(out[4:4+n])
                self.assertEqual(reply["id"], 1)
                self.assertEqual(reply["result"]["version"], 1)
                self.assertEqual(reply["result"]["driver"], name[len("voodoo-driver-"):])
                self.assertEqual(struct.unpack_from("<I", out, 4+n)[0], len(out) - 8 - n)
                closed = json.loads(out[8+n:])
                self.assertEqual(closed["id"], 2)
                self.assertIn("result", closed)

    def test_manifest_structures(self):
        base = "https://github.com/datphalm/Voodoo/releases/download/v2.3.4/"
        sums = {line[66:]: line[:64] for line in self.sums.read_text().splitlines()}
        with zipfile.ZipFile(self.dist / "package-manifests.zip") as z:
            files = {name: z.read(name) for name in z.namelist()}
        win = "voodoo-windows-amd64.zip"
        scoop = json.loads(files["scoop/voodoo.json"])
        self.assertEqual(scoop["version"], "2.3.4")
        self.assertEqual(scoop["license"], "MIT")
        self.assertEqual(scoop["bin"], [tool + ".exe" for tool in release.TOOLS])
        self.assertEqual(scoop["architecture"], {"64bit": {"url": base + win, "hash": sums[win]}})

        for kind, suffix in [("version", ""), ("installer", ".installer"), ("defaultLocale", ".locale.en-US")]:
            data = files[f"winget/datphalm.voodoo{suffix}.yaml"]
            self.assertEqual(data.splitlines()[0].decode(),
                             f"# yaml-language-server: $schema=https://aka.ms/winget-manifest.{kind}.1.10.0.schema.json")
            manifest = read_winget(data)
            self.assertEqual(manifest["ManifestType"], kind)
            self.assertEqual(manifest["ManifestVersion"], "1.10.0")
            self.assertEqual(manifest["PackageIdentifier"], "datphalm.voodoo")
            self.assertEqual(manifest["PackageVersion"], "2.3.4")
            if kind == "defaultLocale":
                self.assertEqual(manifest["License"], "MIT")
                self.assertEqual(manifest["LicenseUrl"], "https://github.com/datphalm/Voodoo/blob/v2.3.4/LICENSE")
            if kind == "installer":
                self.assertEqual(manifest["InstallerType"], "zip")
                self.assertEqual(manifest["NestedInstallerType"], "portable")
                self.assertEqual(manifest["NestedInstallerFiles"],
                                 [{"RelativeFilePath": t + ".exe", "PortableCommandAlias": t} for t in release.TOOLS])
                self.assertEqual(manifest["Installers"], [{"Architecture": "x64", "InstallerUrl": base + win,
                                                            "InstallerSha256": sums[win]}])
            elif kind == "defaultLocale":
                self.assertEqual(manifest["PackageLocale"], "en-US")
                self.assertEqual(manifest["ReleaseNotesUrl"], "https://github.com/datphalm/Voodoo/releases/tag/v2.3.4")
                self.assertEqual(manifest["PackageName"], "voodoo")
            else:
                self.assertEqual(manifest["DefaultLocale"], "en-US")

        brew = files["homebrew/voodoo.rb"].decode()
        if shutil.which("ruby"):
            subprocess.run(["ruby", "-c"], input=brew, text=True, check=True, timeout=20)
        self.assertEqual(re.findall(r'^  version "([^"]+)"$', brew, re.M), ["2.3.4"])
        blocks, downloads = [], {}
        for line in brew.splitlines():
            statement = line.strip()
            if statement == "end":
                self.assertTrue(blocks)
                blocks.pop()
            elif statement.startswith(("class ", "def ")) or statement.endswith(" do"):
                blocks.append(statement)
            elif statement.startswith(("url ", "sha256 ")):
                key = tuple(blocks)
                downloads.setdefault(key, []).append(statement.replace("#{version}", "2.3.4"))
        self.assertEqual(blocks, [])
        expected = {}
        for target, scope in [("darwin-arm64", ("on_macos do", "on_arm do")),
                              ("darwin-amd64", ("on_macos do", "on_intel do")),
                              ("linux-amd64", ("on_linux do",))]:
            bundle = f"voodoo-{target}.tar.gz"
            expected[("class Voodoo < Formula", *scope)] = [f'url "{base}{bundle}"', f'sha256 "{sums[bundle]}"']
        self.assertEqual(downloads, expected)
        install = re.search(r"  def install\n    bin.install (.*?)\n    doc.install", brew, re.S)
        self.assertIsNotNone(install)
        self.assertEqual(json.loads("[" + install[1] + "]"), list(release.TOOLS))
        self.assertIn('license "MIT"', brew)
        self.assertIn('doc.install "THIRD_PARTY_NOTICES.txt", "LICENSE"', brew)
        self.assertIn('assert_match "voodoo #{version}", shell_output("#{bin}/voodoo version")', brew)

    def test_final_checksums_and_manifests(self):
        self.sums.unlink()
        release.write_checksums(self.dist)
        lines = self.sums.read_bytes().splitlines(keepends=True)
        self.assertEqual(len(lines), 45)
        release.verify_manifests("v2.3.4", self.dist)
        with self.assertRaisesRegex(ValueError, "manifest does not match"):
            release.verify_manifests("v2.3.5", self.dist)
        raw = b"".join(lines)
        self.sums.write_bytes(raw.replace(b"  voodoo-", b" *voodoo-"))
        release.verify_manifests("v2.3.4", self.dist)
        windows = next(line for line in lines if line.endswith(b"  voodoo-windows-amd64.zip\n"))
        for damaged in [raw + windows, raw.replace(windows, b""), raw.replace(windows[:64], b"0"*64),
                        raw.replace(windows[:64], b"broken"), raw.replace(windows[66:], b"../unrelated\n")]:
            self.sums.write_bytes(damaged)
            with self.assertRaisesRegex(ValueError, "SHA256SUMS"):
                release.verify_manifests("v2.3.4", self.dist)
        # A valid checksum for a modified ZIP is insufficient if a manifest
        # contains a stale hash or points at another release.
        path = self.dist / "package-manifests.zip"
        with zipfile.ZipFile(path) as z:
            files = {name: z.read(name) for name in z.namelist()}
        files["scoop/voodoo.json"] = files["scoop/voodoo.json"].replace(windows[:64], b"0" * 64)
        release.zip_files(path, files)
        self.sums.unlink()
        release.write_checksums(self.dist)
        with self.assertRaisesRegex(ValueError, "manifest does not match"):
            release.verify_manifests("v2.3.4", self.dist)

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

    def test_playground_is_standalone(self):
        path = self.dist / release.PLAYGROUND
        with zipfile.ZipFile(path) as archive:
            self.assertEqual(archive.namelist(), [*release.PAGES, release.LICENSE])
            original_preview = Path(__file__).resolve().parents[1] / "docs/media/gravity.webp"
            preview = archive.read("media/gravity.webp")
            self.assertEqual(preview, original_preview.read_bytes())
            self.assertIn(b"ANMF", preview)
            self.assertEqual(archive.read(release.LICENSE), (release.HERE.parent / "LICENSE").read_bytes())
            for name in archive.namelist():
                if name != release.LICENSE:
                    self.assertIn(Path(name).suffix, (".html", ".css", ".js", ".json", ".svg",
                                                      ".vtt", ".jpg", ".mp4", ".webp", ".md"))
                if name.endswith((".jpg", ".mp4", ".webp")):
                    self.assertEqual(archive.read(name), (release.HERE.parent / "docs" / name).read_bytes())
                self.assertFalse(archive.getinfo(name).external_attr >> 16 & 0o111)
                if name.endswith(".html"):
                    body = archive.read(name).decode()
                    for link in re.findall(r'(?:src|href|poster)="([^"#]+)', body):
                        if not link.startswith("https://"):
                            self.assertIn(link, archive.namelist())
        # A matching checksum list alone does not establish that the
        # release carries exactly the reviewed browser assets.
        files = release.playground_files()
        files["media/shelf-vi.mp4"] += b"unexpected"
        release.zip_files(path, files)
        self.sums.unlink()
        release.write_checksums(self.dist)
        with self.assertRaisesRegex(ValueError, "playground does not match"):
            release.verify_manifests("v2.3.4", self.dist)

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

    def test_shell_busy_lock(self):
        _, run = self.shell_runner()
        local = ("--from", unix(self.dist))
        lock = self.bin / ".voodoo-install.lock"
        lock.mkdir(parents=True)
        backup = lock / "keep"
        backup.write_bytes(b"pending")
        # Switching archive targets must still find the same host lock,
        # including under /tmp on Linux and /var/folders on macOS.
        for platform in ("Linux/x86_64", "Darwin/arm64"):
            for args in (local, ("--uninstall",)):
                with self.subTest(platform=platform, command=args[0]):
                    self.assertIn("cannot lock", run(*args, platform=platform, success=False))
                    self.assertEqual(backup.read_bytes(), b"pending")
                    self.assertEqual(list(self.bin.iterdir()), [lock])

    def test_shell_parent_link(self):
        _, run = self.shell_runner()
        outside = self.root / "outside"
        outside.mkdir()
        link = self.root / "alias"
        if os.name == "nt":
            # Git Bash recognizes junctions even on hosts without symlink privileges.
            subprocess.run(["powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
                            "$ErrorActionPreference='Stop'; New-Item -ItemType Junction "
                            "-Path $env:TEST_LINK -Target $env:TEST_OUTSIDE | Out-Null"],
                           env=dict(os.environ, TEST_LINK=str(link), TEST_OUTSIDE=str(outside)),
                           check=True, timeout=30)
            self.addCleanup(link.rmdir)
        else:
            link.symlink_to(outside, target_is_directory=True)
        self.bin = link / "new" / "bin"
        self.assertIn("symlink", run("--from", unix(self.dist), success=False))
        self.assertEqual(list(outside.iterdir()), [])
        self.bin = self.root / "new" / ".." / "bin"
        self.assertIn("parent traversal", run("--from", unix(self.dist), success=False))
        self.assertFalse((self.root / "new").exists())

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
        original = (self.dist / "voodoo-linux-amd64").read_bytes()
        self.assertEqual(cli.read_bytes(), original)
        for tool in release.TOOLS:
            self.assertEqual(checksum(self.bin / tool), checksum(self.dist / f"{tool}-linux-amd64"))
        # A modified file must survive an uninstall, including the rollback of
        # files already moved aside before the receipt comparison.
        cli.write_bytes(b"local changes")
        self.assertIn("installed files changed", run("--uninstall", success=False))
        self.assertEqual(cli.read_bytes(), b"local changes")
        cli.write_bytes(original)
        if os.name != "nt":
            cli.unlink()
            cli.symlink_to(self.dist / "voodoo-linux-amd64")
            self.assertIn("symlink", run("--uninstall", success=False))
            cli.unlink()
            cli.write_bytes(original)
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
        self.assertEqual(cli.read_bytes(), original)
        mine = self.bin / "mine"
        mine.write_bytes(b"preserve")
        run("--uninstall")
        run("--uninstall")
        self.assertEqual(list(self.bin.iterdir()), [mine])
        cli.write_bytes(b"unmanaged")
        run(*local, success=False)
        run("--uninstall", success=False)
        self.assertEqual(cli.read_bytes(), b"unmanaged")

    def test_shell_legacy_receipt(self):
        _, run = self.shell_runner()
        local = ("--from", unix(self.dist))
        self.bin.mkdir()
        receipt = self.bin / ".voodoo-install.sha256"
        old = release.TOOLS[:5]
        for tool in old:
            shutil.copyfile(self.dist / f"{tool}-linux-amd64", self.bin / tool)
        receipt.write_bytes("".join(f"{checksum(self.bin / t)}  {t}\n" for t in old).encode())
        mine = self.bin / "voodoo-driver-gfx"
        mine.write_bytes(b"preserve")
        self.assertIn("unmanaged", run(*local, success=False))
        self.assertEqual(mine.read_bytes(), b"preserve")
        self.assertEqual(len(receipt.read_bytes().splitlines()), 5)
        mine.unlink()
        run(*local)
        self.assertEqual(len(receipt.read_bytes().splitlines()), 9)
        run("--uninstall")
        self.assertEqual(list(self.bin.iterdir()), [])


if __name__ == "__main__":
    unittest.main(verbosity=2)
