#!/usr/bin/env python3
"""Download and verify the 7-Zip engine for one packaging target."""

import argparse
import hashlib
from pathlib import Path
import re
import shutil
import stat
import struct
import sys
import tarfile
import tempfile
import urllib.request
import zipfile


FORK = "https://github.com/r404r/7zip/releases/download/26.06-fork.1"
UPSTREAM = "https://github.com/ip7z/7zip/releases/download/26.06"
MANIFEST = Path(__file__).resolve().parent.parent / "assets" / "engine" / "SHA256SUMS"
RELEASES = {
    ("windows", "amd64"): (
        f"{FORK}/7zip-fork-26.06-fork.1-portable-x64.zip",
        ("License.txt", "copying.txt", "7z.dll", "7z.exe"),
    ),
    ("linux", "arm64"): (
        f"{UPSTREAM}/7z2606-linux-arm64.tar.xz",
        ("License.txt", "7zz"),
    ),
    ("darwin", "arm64"): (
        f"{UPSTREAM}/7z2606-mac.tar.xz",
        ("License.txt", "7zz"),
    ),
}


def pinned_digest(asset_name):
    matches = []
    for line in MANIFEST.read_text(encoding="ascii").splitlines():
        digest, _, name = line.partition("  ")
        if name == asset_name:
            matches.append(digest)
    if len(matches) != 1 or not re.fullmatch(r"[a-f0-9]{64}", matches[0]):
        raise RuntimeError(f"expected one valid SHA-256 for {asset_name} in {MANIFEST}")
    return matches[0]


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def download(url, archive):
    expected = pinned_digest(archive.name)
    request = urllib.request.Request(url, headers={"User-Agent": "mygo7z-fetch-engine"})
    with urllib.request.urlopen(request, timeout=30) as response, archive.open("xb") as target:
        shutil.copyfileobj(response, target)
    actual = sha256(archive)
    if actual != expected:
        raise RuntimeError(
            f"SHA-256 mismatch for {archive.name}: expected {expected}, got {actual}"
        )


def extract_members(archive, output, names):
    # Copy only the named regular files. Archive paths and modes never reach DESTDIR.
    if archive.suffix == ".zip":
        with zipfile.ZipFile(archive) as bundle:
            for name in names:
                member = bundle.getinfo(name)
                mode = stat.S_IFMT(member.external_attr >> 16)
                if member.is_dir() or mode not in (0, stat.S_IFREG):
                    raise RuntimeError(f"{archive.name}: {name} is not a regular file")
                with bundle.open(member) as source, (output / name).open("xb") as target:
                    shutil.copyfileobj(source, target)
    else:
        with tarfile.open(archive, "r:xz") as bundle:
            for name in names:
                member = bundle.getmember(name)
                if not member.isfile():
                    raise RuntimeError(f"{archive.name}: {name} is not a regular file")
                with bundle.extractfile(member) as source, (output / name).open("xb") as target:
                    shutil.copyfileobj(source, target)


def check_binary(path, goos):
    with path.open("rb") as source:
        header = source.read(64)
        valid = False
        if goos == "windows" and len(header) == 64 and header[:2] == b"MZ":
            source.seek(struct.unpack_from("<I", header, 0x3C)[0])
            pe = source.read(26)
            if len(pe) == 26 and pe[:4] == b"PE\0\0":
                machine = struct.unpack_from("<H", pe, 4)[0]
                flags = struct.unpack_from("<H", pe, 22)[0]
                magic = struct.unpack_from("<H", pe, 24)[0]
                is_dll = bool(flags & 0x2000)
                valid = machine == 0x8664 and magic == 0x20B and is_dll == (path.suffix == ".dll")
        elif goos == "linux":
            valid = (
                len(header) == 64
                and header[:6] == b"\x7fELF\x02\x01"
                and struct.unpack_from("<H", header, 18)[0] == 183  # EM_AARCH64
            )
        elif goos == "darwin":
            valid = (
                len(header) == 64
                and struct.unpack_from("<4I", header)
                == (0xFEEDFACF, 0x0100000C, 0, 2)  # MH_MAGIC_64, ARM64, ALL, MH_EXECUTE
            )
    if not valid:
        raise RuntimeError(f"{path.name}: unexpected binary format or architecture for {goos}")


def install(staged, destination, names):
    if destination.is_symlink():
        raise RuntimeError(f"destination is a symbolic link: {destination}")
    destination.mkdir(exist_ok=True)

    missing = []
    for name in names:
        source = staged / name
        target = destination / name
        if target.is_symlink():
            raise RuntimeError(f"refusing to replace {target}")
        if not target.exists():
            missing.append(name)
        elif not target.is_file() or sha256(target) != sha256(source):
            raise RuntimeError(f"refusing to replace different file {target}")
        elif source.stat().st_mode & stat.S_IXUSR and not target.stat().st_mode & stat.S_IXUSR:
            raise RuntimeError(f"existing engine is not executable: {target}")

    installed = []
    try:
        # Place the launcher last, after license texts and any required DLL.
        for name in missing:
            source = staged / name
            target = destination / name
            with source.open("rb") as data, target.open("xb") as output:
                installed.append(target)
                shutil.copyfileobj(data, output)
            target.chmod(stat.S_IMODE(source.stat().st_mode))
    except (OSError, KeyboardInterrupt):
        for target in reversed(installed):
            target.unlink(missing_ok=True)
        raise


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("goos")
    parser.add_argument("goarch")
    parser.add_argument("destdir", type=Path)
    args = parser.parse_args()

    platform = (args.goos, args.goarch)
    if platform not in RELEASES:
        parser.error("supported targets: windows amd64, linux arm64, darwin arm64")
    url, names = RELEASES[platform]
    destination = args.destdir.absolute()

    try:
        destination.parent.mkdir(parents=True, exist_ok=True)
        with tempfile.TemporaryDirectory(prefix=".fetch-engine-", dir=destination.parent) as work:
            work = Path(work)
            archive = work / url.rsplit("/", 1)[1]
            download(url, archive)
            staged = work / "engine"
            staged.mkdir()
            extract_members(archive, staged, names)
            for name in names:
                binary = name == "7zz" or name.endswith((".exe", ".dll"))
                if binary:
                    check_binary(staged / name, args.goos)
                (staged / name).chmod(0o755 if name == "7zz" else 0o644)
            install(staged, destination, names)
    except (OSError, RuntimeError, EOFError, KeyError, tarfile.TarError, zipfile.BadZipFile) as error:
        print(f"fetch-engine: {error}", file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("fetch-engine: interrupted", file=sys.stderr)
        return 130
    print(f"Verified {archive.name} and installed 7-Zip 26.06 to {destination}")
    return 0


if __name__ == "__main__":
    sys.exit(main())
