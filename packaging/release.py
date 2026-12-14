"""Build deterministic archives and render manifests from the actual release files."""

import argparse
import gzip
import hashlib
import re
import tarfile
import zipfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
PLATFORMS = ("windows-amd64", "linux-amd64", "darwin-amd64", "darwin-arm64")
TOOLS = ("voodoo", "voodoo-driver-android", "voodoo-driver-audio",
         "voodoo-driver-fsclip", "voodoo-driver-sysmon")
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


def package(tag, dist):
    if not re.fullmatch(r"v(0|[1-9][0-9]*)(\.(0|[1-9][0-9]*)){2}", tag):
        raise ValueError("expected a stable release tag such as v1.0.0")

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
    parser.add_argument("tag")
    parser.add_argument("dist", type=Path)
    args = parser.parse_args()
    package(args.tag, args.dist)
