"""Build deterministic archives and render manifests from the actual release files."""

import argparse
import gzip
import hashlib
import os
import re
import shutil
import subprocess
import tarfile
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLATFORMS = ("windows-amd64", "linux-amd64", "darwin-amd64", "darwin-arm64")
PACKAGES = {
    "voodoo": "./cmd/voodoo",
    **{f"voodoo-driver-{d}": f"./cmd/voodoo-driver-{d}" for d in ("android", "audio", "fsclip", "sysmon")},
    **{f"voodoo-driver-{d}": f"./drivers/{d}" for d in ("native", "gfx", "vm", "net")},
}
TOOLS = tuple(PACKAGES)
NOTICES = "THIRD_PARTY_NOTICES.txt"
LICENSE = "LICENSE"
PLAYGROUND = "playground.zip"
# No executables, source checkouts, build tools or network required.
PAGES = (
    "index.html", "app.js", "styles.css",
    "gravity.html", "gravity.css", "gravity.js", "gravity-signal.js",
    "media/rift.webp", "media/rift-still.jpg",
    "media/gravity.webp", "media/gravity-still.jpg",
    "assets/mark.svg", "assets/voodoo-logo-dark.svg",
    "gallery.html", "gallery.css", "gallery.js",
    "reference.html", "reference.css", "reference.js", "trace.json",
    "media/README.md", "media/scene-home.jpg", "media/scene-wire.jpg",
    "media/scene-dust.jpg", "media/scene-heart.jpg",
    "media/shelf.jpg", "media/shelf.mp4", "media/shelf-vi.mp4",
    "media/shelf.en.vtt", "media/shelf.vi.vtt",
    "media/webgl.jpg", "media/clips/01-webgl.mp4",
    "media/window-portal.jpg", "media/clips/02-window-portal.mp4",
    "media/vscode.jpg", "media/clips/03-vscode.mp4",
    "media/notepad-chrome.jpg", "media/clips/04-notepad-chrome.mp4",
)
MANIFESTS = ("homebrew/voodoo.rb", "scoop/voodoo.json", "winget/datphalm.voodoo.yaml",
             "winget/datphalm.voodoo.installer.yaml", "winget/datphalm.voodoo.locale.en-US.yaml")
ARCHIVES = {p: f"voodoo-{p}" + (".zip" if p.startswith("windows-") else ".tar.gz") for p in PLATFORMS}
DIRECT = tuple(f"{name}-{p}" + (".exe" if p.startswith("windows-") else "")
               for p in PLATFORMS for name in TOOLS)
ASSETS = (*DIRECT, *ARCHIVES.values(), "install.sh", "install.ps1", NOTICES, "package-manifests.zip", PLAYGROUND)


def digest(path):
    if path.is_symlink() or not path.is_file() or path.stat().st_size == 0:
        raise ValueError(f"missing or invalid input: {path.name}")
    h = hashlib.sha256()
    with path.open("rb") as stream:
        for chunk in iter(lambda: stream.read(1 << 20), b""):
            h.update(chunk)
    return h.hexdigest()


def write_checksums(dist):
    lines = [f"{digest(dist / name)}  {name}\n" for name in sorted(ASSETS)]
    with (dist / "SHA256SUMS").open("xb") as output:
        output.write("".join(lines).encode("ascii"))


def render_manifests(tag, sums):
    validate_tag(tag)
    fields = {"VERSION": tag[1:]}
    for platform, name in ARCHIVES.items():
        if not re.fullmatch("[a-f0-9]{64}", sums.get(name, "")):
            raise ValueError(f"missing or invalid checksum for {name}")
        fields[platform.upper().replace("-", "_")] = sums[name]
    manifests = {}
    for name in MANIFESTS:
        text = (HERE / name).read_text(encoding="utf-8")
        for key, value in fields.items():
            text = text.replace(f"@{key}@", value)
        if "@" in text:
            raise ValueError(f"unresolved placeholder in {name}")
        manifests[name] = text.encode("utf-8")
    return manifests


def verify_manifests(tag, dist):
    """Bind the final published checksums, archive bytes and all five manifest files."""
    validate_tag(tag)
    sums = {}
    for line in (dist / "SHA256SUMS").read_text(encoding="ascii").splitlines():
        match = re.fullmatch(r"([a-f0-9]{64}) [ *]([A-Za-z0-9_.-]+)", line)
        if not match or match[2] not in ASSETS or match[2] in sums:
            raise ValueError("unexpected or duplicate SHA256SUMS entry")
        sums[match[2]] = match[1]
    for name in ASSETS:
        if name not in sums or digest(dist / name) != sums[name]:
            raise ValueError(f"missing or incorrect SHA256SUMS entry for {name}")
    with zipfile.ZipFile(dist / PLAYGROUND) as archive:
        if archive.namelist() != [*PAGES, LICENSE]:
            raise ValueError("unexpected playground files")
        for name, data in playground_files().items():
            if archive.getinfo(name).file_size != len(data) or archive.read(name) != data:
                raise ValueError(f"playground does not match the checkout: {name}")
    expected = render_manifests(tag, sums)
    with zipfile.ZipFile(dist / "package-manifests.zip") as archive:
        if sorted(archive.namelist()) != sorted(expected):
            raise ValueError("unexpected manifest set")
        for name, data in expected.items():
            if archive.getinfo(name).file_size != len(data) or archive.read(name) != data:
                raise ValueError(f"manifest does not match {tag} and SHA256SUMS: {name}")


def zip_files(path, files):
    with zipfile.ZipFile(path, "w") as archive:
        for name, data in files.items():
            entry = zipfile.ZipInfo(name)
            entry.create_system = 3
            entry.external_attr = (0o100755 if name.endswith(".exe") else 0o100644) << 16
            method = zipfile.ZIP_STORED if name.endswith((".jpg", ".mp4", ".webp")) else zipfile.ZIP_DEFLATED
            archive.writestr(entry, data, compress_type=method)


def playground_files():
    # Normalize text for repeatable bundles across Windows and Linux.
    docs = HERE.parent / "docs"
    files = {}
    for name in PAGES:
        source = docs / name
        if not source.is_file() or source.is_symlink() or not source.resolve().is_relative_to(docs.resolve()):
            raise ValueError(f"invalid playground input: {name}")
        if source.suffix in (".jpg", ".mp4", ".webp"):
            files[name] = source.read_bytes()
        else:
            files[name] = source.read_text(encoding="utf-8").encode("utf-8")
    files[LICENSE] = (HERE.parent / LICENSE).read_bytes()
    return files


def tar_files(output, files):
    with gzip.GzipFile(filename="", mode="wb", fileobj=output, mtime=0) as stream:
        with tarfile.open(fileobj=stream, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for name, source in files.items():
                entry = tarfile.TarInfo(name)
                entry.mode = 0o644 if name in (NOTICES, LICENSE) else 0o755
                entry.size = source.stat().st_size
                with source.open("rb") as data:
                    archive.addfile(entry, data)


def validate_tag(tag):
    if not re.fullmatch(r"v(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}", tag):
        raise ValueError("expected a stable release tag such as v1.0.0")


def build_platform(platform, dist):
    """Build the exact same commands in CI, the release job and the installer tests."""
    if platform not in PLATFORMS:
        raise ValueError(f"unsupported release target: {platform}")
    goos, arch = platform.split("-")
    env = dict(os.environ, GOOS=goos, GOARCH=arch, CGO_ENABLED="0", GOFLAGS="-mod=readonly")
    suffix = ".exe" if goos == "windows" else ""
    for tool, package_name in PACKAGES.items():
        output = dist / f"{tool}-{platform}{suffix}"
        subprocess.run(["go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
                        "-o", str(output.resolve()), package_name], check=True, env=env, cwd=HERE.parent)


def build(dist):
    dist.mkdir()
    for platform in PLATFORMS:
        build_platform(platform, dist)
    goroot = subprocess.check_output(["go", "env", "GOROOT"], cwd=HERE.parent, text=True).strip()
    websocket = subprocess.check_output(["go", "list", "-mod=readonly", "-m", "-f", "{{.Dir}}",
                                         "github.com/coder/websocket"], cwd=HERE.parent, text=True).strip()
    with (dist / NOTICES).open("w", encoding="utf-8", newline="\n") as stream:
        stream.write("Go runtime and standard library\n\n")
        stream.write((Path(goroot) / "LICENSE").read_text(encoding="utf-8"))
        stream.write("\ngithub.com/coder/websocket\n\n")
        stream.write((Path(websocket) / "LICENSE.txt").read_text(encoding="utf-8"))
    for script in ("install.sh", "install.ps1"):
        shutil.copyfile(HERE.parent / "scripts" / script, dist / script)


def package(tag, dist):
    validate_tag(tag)
    sums = {}
    for platform in PLATFORMS:
        windows = platform == "windows-amd64"
        suffix = ".exe" if windows else ""
        files = {name + suffix: dist / f"{name}-{platform}{suffix}" for name in TOOLS}
        files[NOTICES] = dist / NOTICES
        files[LICENSE] = HERE.parent / LICENSE
        for source in files.values():
            if source.is_symlink() or not source.is_file() or source.stat().st_size == 0:
                raise ValueError(f"missing or invalid input: {source}")
        path = dist / ARCHIVES[platform]
        if windows:
            zip_files(path, {name: src.read_bytes() for name, src in files.items()})
        else:
            with path.open("wb") as output:
                tar_files(output, files)
        sums[path.name] = digest(path)
    zip_files(dist / "package-manifests.zip", render_manifests(tag, sums))
    zip_files(dist / PLAYGROUND, playground_files())


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--build", action="store_true", help="build all inputs in a new directory first")
    mode.add_argument("--verify-manifests", action="store_true", help="verify a complete distribution against SHA256SUMS")
    mode.add_argument("--platform", choices=PLATFORMS, help="build commands only for this platform")
    mode.add_argument("--playground", action="store_true", help="package the offline website only in a new directory")
    parser.add_argument("tag", nargs="?")
    parser.add_argument("dist", type=Path)
    args = parser.parse_args()
    if args.playground:
        if args.tag:
            parser.error("--playground takes no tag")
        args.dist.mkdir()
        zip_files(args.dist / PLAYGROUND, playground_files())
    elif args.platform:
        if args.tag:
            parser.error("--platform takes no tag")
        args.dist.mkdir()
        build_platform(args.platform, args.dist)
    else:
        if not args.tag:
            parser.error("packaging requires a stable release tag")
        validate_tag(args.tag)
        if args.verify_manifests:
            verify_manifests(args.tag, args.dist)
        else:
            if args.build:
                build(args.dist)
            package(args.tag, args.dist)
            if args.build:
                write_checksums(args.dist)
                verify_manifests(args.tag, args.dist)
