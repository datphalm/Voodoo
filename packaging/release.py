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


def zip_files(path, files):
    with zipfile.ZipFile(path, "w") as archive:
        for name, data in files.items():
            entry = zipfile.ZipInfo(name)
            entry.create_system = 3
            entry.external_attr = (0o100755 if name.endswith(".exe") else 0o100644) << 16
            archive.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED)


def tar_files(output, files):
    with gzip.GzipFile(filename="", mode="wb", fileobj=output, mtime=0) as stream:
        with tarfile.open(fileobj=stream, mode="w", format=tarfile.USTAR_FORMAT) as archive:
            for name, source in files.items():
                entry = tarfile.TarInfo(name)
                entry.mode = 0o644 if name == NOTICES else 0o755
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
    fields = {"VERSION": tag[1:]}
    for platform in PLATFORMS:
        windows = platform == "windows-amd64"
        suffix = ".exe" if windows else ""
        files = {name + suffix: dist / f"{name}-{platform}{suffix}" for name in TOOLS}
        files[NOTICES] = dist / NOTICES
        for source in files.values():
            if source.is_symlink() or not source.is_file() or source.stat().st_size == 0:
                raise ValueError(f"missing or invalid input: {source}")
        path = dist / (f"voodoo-{platform}" + (".zip" if windows else ".tar.gz"))
        if windows:
            zip_files(path, {name: src.read_bytes() for name, src in files.items()})
        else:
            with path.open("wb") as output:
                tar_files(output, files)
        fields[platform.upper().replace("-", "_")] = hashlib.sha256(path.read_bytes()).hexdigest()

    manifests = {}
    for name in ("homebrew/voodoo.rb", "scoop/voodoo.json", "winget/datphalm.voodoo.yaml",
                 "winget/datphalm.voodoo.installer.yaml", "winget/datphalm.voodoo.locale.en-US.yaml"):
        text = (HERE / name).read_text(encoding="utf-8")
        text = re.sub(r"@([A-Z0-9_]+)@", lambda m: fields[m[1]], text)
        manifests[name] = text.encode("utf-8")
    zip_files(dist / "package-manifests.zip", manifests)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--build", action="store_true", help="build all inputs in a new directory first")
    mode.add_argument("--platform", choices=PLATFORMS, help="build commands only for this platform")
    parser.add_argument("tag", nargs="?")
    parser.add_argument("dist", type=Path)
    args = parser.parse_args()
    if args.platform:
        if args.tag:
            parser.error("--platform takes no tag")
        args.dist.mkdir()
        build_platform(args.platform, args.dist)
    else:
        if not args.tag:
            parser.error("packaging requires a stable release tag")
        validate_tag(args.tag)
        if args.build:
            build(args.dist)
        package(args.tag, args.dist)
