#!/usr/bin/env python3
"""Build or check the three local MyGo7z packages.

One command fetches the pinned 7-Zip 26.06 engines, links each engine
SHA-256 into the app, and writes a Windows ZIP, a Linux tar.gz, and a
macOS tar.gz that contains MyGo7z.app. Signing is recorded separately.
"""

import argparse
import gzip
import hashlib
import io
import os
from pathlib import Path
import plistlib
import re
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile
import time
import zipfile


ROOT = Path(__file__).resolve().parent.parent
DIST = ROOT / "dist"
GO = Path("/data/work/mygo7z-t0-desktop/go/bin/go")
LINKER = "github.com/r404r/mygo7z/internal/engine.bundleSHA256"
# Stable numeric CFBundleVersion for this local package. Increment it before
# a later distribution. The Git commit stays in the package README.
BUNDLE_VERSION = "1.0.0"
BUNDLE_VERSION_RE = re.compile(r"[0-9]+(?:\.[0-9]+){0,2}\Z")
ARCHIVE_NAMES = (
    "mygo7z-windows-amd64.zip",
    "mygo7z-linux-arm64.tar.gz",
    "mygo7z-darwin-arm64.tar.gz",
)


class PackageError(RuntimeError):
    pass


def sha256(path):
    digest = hashlib.sha256()
    with path.open("rb") as source:
        for block in iter(lambda: source.read(1024 * 1024), b""):
            digest.update(block)
    return digest.hexdigest()


def run(cmd, **kwargs):
    completed = subprocess.run(cmd, cwd=ROOT, text=True, **kwargs)
    if completed.returncode != 0:
        detail = completed.stderr if isinstance(completed.stderr, str) else ""
        raise PackageError(f"command failed ({completed.returncode}): {' '.join(cmd)}\n{detail}")
    return completed


def git_head():
    completed = run(["git", "rev-parse", "HEAD"], capture_output=True)
    head = completed.stdout.strip()
    if len(head) != 40:
        raise PackageError(f"unexpected git HEAD: {head}")
    return head


def git_time():
    completed = run(["git", "log", "-1", "--format=%ct"], capture_output=True)
    return int(completed.stdout.strip())


def require_go():
    if not GO.is_file():
        raise PackageError(f"pinned Go 1.27.3 is missing: {GO}")
    completed = run([str(GO), "version"], capture_output=True)
    if "go1.27.3 " not in completed.stdout:
        raise PackageError(f"pinned Go is not 1.27.3: {completed.stdout.strip()}")
    return GO


def check_binary(path, goos, want_dll):
    with path.open("rb") as source:
        header = source.read(64)
        valid = False
        kind = "unknown"
        if goos == "windows" and len(header) >= 64 and header[:2] == b"MZ":
            source.seek(struct.unpack_from("<I", header, 0x3C)[0])
            pe = source.read(26)
            if len(pe) == 26 and pe[:4] == b"PE\0\0":
                machine = struct.unpack_from("<H", pe, 4)[0]
                flags = struct.unpack_from("<H", pe, 22)[0]
                magic = struct.unpack_from("<H", pe, 24)[0]
                is_dll = bool(flags & 0x2000)
                valid = machine == 0x8664 and magic == 0x20B and is_dll == want_dll
                kind = "pe-amd64-dll" if is_dll else "pe-amd64-exe"
        elif goos == "linux" and not want_dll:
            valid = (
                len(header) >= 20
                and header[:6] == b"\x7fELF\x02\x01"
                and struct.unpack_from("<H", header, 18)[0] == 183
            )
            kind = "elf-aarch64"
        elif goos == "darwin" and not want_dll:
            valid = (
                len(header) >= 16
                and struct.unpack_from("<4I", header)
                == (0xFEEDFACF, 0x0100000C, 0, 2)
            )
            kind = "macho-arm64-execute"
    if not valid:
        raise PackageError(f"{path.name}: unexpected binary format for {goos}")
    return kind


def place(destination, data, mode):
    destination.parent.mkdir(parents=True, exist_ok=True)
    with destination.open("xb") as output:
        output.write(data)
    os.chmod(destination, mode)


def readme(spec, head, digest, when):
    if spec["goos"] == "windows":
        start = (
            "Start the application from this folder:\r\n"
            "  mygo7z.exe\r\n"
            "  mygo7z.exe --open archive.7z\r\n"
            "  mygo7z.exe --extract-to C:\\output archive.7z\r\n"
            "\r\n"
            "Keep 7z.exe and 7z.dll in this same folder. The window looks for both beside mygo7z.exe.\r\n"
        )
        signing = (
            "Signing: unsigned Windows cross-build. Authenticode and SmartScreen were not run. "
            "Windows on-device checks are deferred.\r\n"
        )
    elif spec["goos"] == "linux":
        start = (
            "Start the application from this directory, in a desktop session with GTK 3:\n"
            "  ./mygo7z\n"
            "  ./mygo7z --open archive.7z\n"
            "  ./mygo7z --extract-to /path/to/output archive.7z\n"
            "\n"
            "Keep 7zz in this directory, next to mygo7z. Both files are executable.\n"
        )
        signing = "Signing: unsigned Linux build. This package is not a published release.\n"
    else:
        start = (
            "Start the application on Apple Silicon:\n"
            "  open MyGo7z.app\n"
            "  MyGo7z.app/Contents/MacOS/mygo7z --open archive.7z\n"
            "  MyGo7z.app/Contents/MacOS/mygo7z --extract-to /path/to/output archive.7z\n"
            "\n"
            "The engine is MyGo7z.app/Contents/MacOS/7zz and must stay beside the application.\n"
        )
        signing = (
            "Signing: unsigned macOS cross-build made on Linux. Developer ID signing and notarization were not run.\n"
            f"CFBundleVersion is {BUNDLE_VERSION}. Increment that build number before a later distribution. The Git commit remains on the Build commit line.\n"
            "On an authorized Mac, sign the nested 7zz, hash those bytes, rebuild the app, then sign the outer bundle:\n"
            "  CODESIGN_IDENTITY=\"Developer ID Application: Name (TEAMID)\" sh scripts/sign-macos.sh /path/to/MyGo7z.app\n"
            "After MyGo7z.app is signed, make a ZIP with ditto and submit that ZIP. Do not submit the local tar.gz.\n"
            "  ditto -c -k --keepParent MyGo7z.app MyGo7z.zip\n"
            "  xcrun notarytool submit MyGo7z.zip --keychain-profile \"<profile>\" --wait\n"
            "Confirm the submit result is Accepted, then attach the ticket and verify the app:\n"
            "  xcrun stapler staple MyGo7z.app\n"
            "  xcrun stapler validate MyGo7z.app\n"
            "  codesign --verify --strict --verbose=2 MyGo7z.app\n"
            "If the ZIP is distributed, rebuild it from the stapled app:\n"
            "  ditto -c -k --keepParent MyGo7z.app MyGo7z.zip\n"
        )
    lines = [
        f"MyGo7z local package for {spec['goos']}/{spec['goarch']}",
        "",
        "This is an unsigned local package for proof-of-concept checks. It is not notarized and it is not a published release.",
        "",
        start.rstrip("\n").replace("\r\n", "\n"),
        "",
        "License.txt is the 7-Zip license shipped with the pinned engine and must stay in the package.",
        "Windows also includes copying.txt from that engine.",
        "SHA256SUMS lists every other file. Rebuild the list after any signature changes the engine bytes.",
        "The application stores the digest below and checks the shipped engine files against it before starting 7-Zip. Windows checks 7z.exe, then 7z.dll. Linux and macOS check 7zz.",
        "",
        f"Build commit: {head}",
        "Go: go1.27.3",
        "CGO_ENABLED: 0",
        "GOFLAGS: -mod=readonly",
        "Build flags: -trimpath",
        f"Linker: -buildid= -X {LINKER}={digest}",
        f"bundleSHA256: {digest}",
        f"SOURCE_DATE_EPOCH: {when}",
        signing.rstrip("\n"),
        "",
        "Rebuild all three packages from the repository root:",
        "  sh scripts/package-t6.sh",
        "",
    ]
    text = "\n".join(lines)
    if spec["goos"] == "windows":
        text = text.replace("\n", "\r\n")
    return text.encode("utf-8")


def info_plist():
    # 0.0.0 marks an unreleased local bundle. CFBundleVersion is the stable
    # numeric build. The Git commit is recorded in the package README.
    text = f"""<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleExecutable</key>
	<string>mygo7z</string>
	<key>CFBundleIdentifier</key>
	<string>com.r404r.mygo7z</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>MyGo7z</string>
	<key>CFBundleDisplayName</key>
	<string>MyGo7z</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>0.0.0</string>
	<key>CFBundleVersion</key>
	<string>{BUNDLE_VERSION}</string>
	<key>LSMinimumSystemVersion</key>
	<string>12.0</string>
	<key>NSHighResolutionCapable</key>
	<true/>
</dict>
</plist>
"""
    return text.encode("utf-8")


def fetch_engine(goos, goarch, destination):
    cmd = [sys.executable, "scripts/fetch-engine.py", goos, goarch, str(destination)]
    last = None
    for attempt in (1, 2):
        if destination.exists():
            shutil.rmtree(destination)
        completed = subprocess.run(cmd, cwd=ROOT, text=True, capture_output=True)
        if completed.returncode == 0:
            print(completed.stdout.strip())
            return
        last = completed.stderr.strip() or completed.stdout.strip()
        print(f"fetch {goos}/{goarch} attempt {attempt} failed: {last}", file=sys.stderr)
    raise PackageError(f"fetch-engine failed twice for {goos}/{goarch}: {last}")


def build_app(goos, goarch, destination, digest, when):
    destination.parent.mkdir(parents=True, exist_ok=True)
    ldflags = f"-buildid= -X {LINKER}={digest}"
    cmd = [
        str(GO), "build", "-trimpath",
        "-ldflags", ldflags, "-o", str(destination), "./cmd/app",
    ]
    env = os.environ.copy()
    env["GOOS"] = goos
    env["GOARCH"] = goarch
    env["CGO_ENABLED"] = "0"
    env["GOFLAGS"] = "-mod=readonly"
    env["GOTOOLCHAIN"] = "local"
    env["SOURCE_DATE_EPOCH"] = str(when)
    env["PATH"] = str(GO.parent) + os.pathsep + env.get("PATH", "")
    last = None
    for attempt in (1, 2):
        if destination.exists():
            destination.unlink()
        completed = subprocess.run(cmd, cwd=ROOT, text=True, capture_output=True, env=env)
        if completed.returncode == 0 and destination.is_file():
            if completed.stderr.strip():
                print(completed.stderr.strip(), file=sys.stderr)
            assert_link_flag(goos, goarch, digest, when, ldflags)
            return ldflags
        last = (completed.stderr or completed.stdout or "").strip()
        print(f"build {goos}/{goarch} attempt {attempt} failed: {last}", file=sys.stderr)
    raise PackageError(f"go build failed twice for {goos}/{goarch}: {last}")


def assert_link_flag(goos, goarch, digest, when, ldflags):
    cmd = [
        str(GO), "build", "-n", "-trimpath",
        "-ldflags", ldflags, "-o", str(DIST / ".link-proof"), "./cmd/app",
    ]
    env = os.environ.copy()
    env["GOOS"] = goos
    env["GOARCH"] = goarch
    env["CGO_ENABLED"] = "0"
    env["GOFLAGS"] = "-mod=readonly"
    env["GOTOOLCHAIN"] = "local"
    env["SOURCE_DATE_EPOCH"] = str(when)
    env["PATH"] = str(GO.parent) + os.pathsep + env.get("PATH", "")
    completed = subprocess.run(cmd, cwd=ROOT, text=True, capture_output=True, env=env)
    blob = completed.stdout + "\n" + completed.stderr
    needle = f"-X {LINKER}={digest}"
    if completed.returncode != 0 or needle not in blob or "/link " not in blob:
        raise PackageError(f"link command for {goos}/{goarch} did not include {needle}")
    print(f"link proof {goos}/{goarch} contains {needle}")


def write_sums(root, sum_rel):
    files = []
    for path in root.rglob("*"):
        if not path.is_file() or path.is_symlink():
            continue
        rel = path.relative_to(root).as_posix()
        if rel == sum_rel:
            continue
        files.append(rel)
    lines = [f"{sha256(root / rel)}  {rel}" for rel in sorted(files)]
    text = ("\n".join(lines) + "\n").encode("ascii")
    place(root / sum_rel, text, 0o644)
    return text.decode("ascii")


TARGETS = (
    {
        "goos": "windows",
        "goarch": "amd64",
        "archive": "mygo7z-windows-amd64.zip",
        "kind": "zip",
        "root": "mygo7z-windows-amd64",
        "sum_rel": "SHA256SUMS",
        "app_rel": "mygo7z.exe",
        "engines": ("7z.exe", "7z.dll"),
        "engine_dll": {"7z.dll": True, "7z.exe": False, "mygo7z.exe": False},
        "licenses": ("License.txt", "copying.txt"),
        "modes": {
            "mygo7z.exe": 0o644,
            "7z.exe": 0o644,
            "7z.dll": 0o644,
            "License.txt": 0o644,
            "copying.txt": 0o644,
            "README.txt": 0o644,
            "SHA256SUMS": 0o644,
        },
    },
    {
        "goos": "linux",
        "goarch": "arm64",
        "archive": "mygo7z-linux-arm64.tar.gz",
        "kind": "tar",
        "root": "mygo7z-linux-arm64",
        "sum_rel": "SHA256SUMS",
        "app_rel": "mygo7z",
        "engines": ("7zz",),
        "engine_dll": {"7zz": False, "mygo7z": False},
        "licenses": ("License.txt",),
        "modes": {
            "mygo7z": 0o755,
            "7zz": 0o755,
            "License.txt": 0o644,
            "README.txt": 0o644,
            "SHA256SUMS": 0o644,
        },
    },
    {
        "goos": "darwin",
        "goarch": "arm64",
        "archive": "mygo7z-darwin-arm64.tar.gz",
        "kind": "tar",
        "root": "MyGo7z.app",
        "sum_rel": "Contents/Resources/SHA256SUMS",
        "app_rel": "Contents/MacOS/mygo7z",
        "engines": ("Contents/MacOS/7zz",),
        "engine_dll": {
            "Contents/MacOS/7zz": False,
            "Contents/MacOS/mygo7z": False,
        },
        "licenses": ("Contents/Resources/License.txt",),
        "modes": {
            "Contents/Info.plist": 0o644,
            "Contents/PkgInfo": 0o644,
            "Contents/MacOS/mygo7z": 0o755,
            "Contents/MacOS/7zz": 0o755,
            "Contents/Resources/License.txt": 0o644,
            "Contents/Resources/README.txt": 0o644,
            "Contents/Resources/SHA256SUMS": 0o644,
        },
    },
)


def assemble(spec, fetch_dir, app_path, head, when):
    root = fetch_dir.parent / "tree" / spec["root"]
    if root.exists():
        shutil.rmtree(root)
    if spec["goos"] == "darwin":
        engine_sources = {"Contents/MacOS/7zz": fetch_dir / "7zz"}
        license_sources = {"Contents/Resources/License.txt": fetch_dir / "License.txt"}
        app_rel = "Contents/MacOS/mygo7z"
        readme_rel = "Contents/Resources/README.txt"
    else:
        engine_sources = {name: fetch_dir / name for name in spec["engines"]}
        license_sources = {name: fetch_dir / name for name in spec["licenses"]}
        app_rel = spec["app_rel"]
        readme_rel = "README.txt"
    digest = ",".join(sha256(fetch_dir / Path(rel).name) for rel in spec["engines"])
    for rel, source in {**engine_sources, **license_sources}.items():
        place(root / rel, source.read_bytes(), spec["modes"][rel])
    place(root / app_rel, app_path.read_bytes(), spec["modes"][app_rel])
    if spec["goos"] == "darwin":
        place(root / "Contents/Info.plist", info_plist(), 0o644)
        place(root / "Contents/PkgInfo", b"APPL????", 0o644)
    place(root / readme_rel, readme(spec, head, digest, when), 0o644)
    write_sums(root, spec["sum_rel"])
    return root, digest


def pack(spec, tree, destination, when):
    destination.parent.mkdir(parents=True, exist_ok=True)
    partial = destination.with_name(destination.name + ".partial")
    if partial.exists():
        partial.unlink()
    if spec["kind"] == "zip":
        stamp = time.gmtime(when)
        date_time = stamp[:6]
        with zipfile.ZipFile(partial, "w") as archive:
            for path in sorted(p for p in tree.rglob("*") if p.is_file()):
                rel = path.relative_to(tree).as_posix()
                info = zipfile.ZipInfo(f"{spec['root']}/{rel}", date_time)
                info.compress_type = zipfile.ZIP_DEFLATED
                info.create_system = 3
                info.external_attr = (spec["modes"][rel] & 0xFFFF) << 16
                archive.writestr(info, path.read_bytes())
    else:
        with partial.open("wb") as raw, gzip.GzipFile(filename="", mode="wb", fileobj=raw, mtime=when) as gz:
            with tarfile.open(fileobj=gz, mode="w", format=tarfile.GNU_FORMAT) as tar:
                directories = {spec["root"]}
                files = []
                for path in tree.rglob("*"):
                    rel = path.relative_to(tree).as_posix()
                    arc = f"{spec['root']}/{rel}"
                    if path.is_dir():
                        directories.add(arc)
                    elif path.is_file():
                        parent = spec["root"]
                        for part in rel.split("/")[:-1]:
                            parent = f"{parent}/{part}"
                            directories.add(parent)
                        files.append((arc, path, spec["modes"][rel]))
                for arc in sorted(directories):
                    info = tarfile.TarInfo(arc)
                    info.type = tarfile.DIRTYPE
                    info.mode = 0o755
                    info.mtime = when
                    info.uid = 0
                    info.gid = 0
                    info.uname = "root"
                    info.gname = "root"
                    tar.addfile(info)
                for arc, path, mode in sorted(files):
                    data = path.read_bytes()
                    info = tarfile.TarInfo(arc)
                    info.size = len(data)
                    info.mode = mode
                    info.mtime = when
                    info.uid = 0
                    info.gid = 0
                    info.uname = "root"
                    info.gname = "root"
                    tar.addfile(info, io.BytesIO(data))
    os.chmod(partial, 0o644)
    partial.replace(destination)


def require_bundle_version(plist_bytes):
    try:
        parsed = plistlib.loads(plist_bytes)
    except Exception as exc:
        raise PackageError(f"cannot parse macOS Info.plist: {exc}") from exc
    value = parsed.get("CFBundleVersion")
    if not isinstance(value, str) or BUNDLE_VERSION_RE.fullmatch(value) is None:
        raise PackageError(
            "CFBundleVersion must be one to three period-separated numbers, "
            f"got {value!r}"
        )
    if value != BUNDLE_VERSION:
        raise PackageError(f"CFBundleVersion is {value!r}, expected {BUNDLE_VERSION}")
    return value


def parse_sums(text):
    found = {}
    for line in text.splitlines():
        digest, sep, name = line.partition("  ")
        if sep != "  " or len(digest) != 64 or not name or name in found:
            raise PackageError(f"malformed checksum line: {line}")
        found[name] = digest
    return found


def safe_extract(bundle, destination):
    for info in bundle.getmembers():
        name = info.name
        if name.startswith("/") or ".." in name.split("/"):
            raise PackageError(f"refusing archive path: {name}")
        target = destination / name
        if info.isdir():
            target.mkdir(parents=True, exist_ok=True)
            os.chmod(target, info.mode & 0o777)
            continue
        if not info.isfile():
            raise PackageError(f"refusing special archive member: {name}")
        target.parent.mkdir(parents=True, exist_ok=True)
        source = bundle.extractfile(info)
        if source is None:
            raise PackageError(f"missing archive member: {name}")
        with source, target.open("wb") as output:
            shutil.copyfileobj(source, output)
        os.chmod(target, info.mode & 0o777)


def member_mode(spec, rel, info):
    if spec["kind"] == "zip":
        return (info.external_attr >> 16) & 0o777
    return info.mode & 0o777


def inspect(archive, spec, head):
    with tempfile.TemporaryDirectory(prefix=".package-check-", dir=archive.parent) as work:
        work = Path(work)
        if spec["kind"] == "zip":
            with zipfile.ZipFile(archive) as bundle:
                infos = {info.filename: info for info in bundle.infolist()}
                for info in infos.values():
                    if info.filename.startswith("/") or ".." in info.filename.split("/"):
                        raise PackageError(f"refusing archive path: {info.filename}")
                    if info.is_dir() or info.filename.endswith("/"):
                        raise PackageError(f"unexpected directory entry: {info.filename}")
                    mode = stat.S_IFMT(info.external_attr >> 16)
                    if mode not in (0, stat.S_IFREG):
                        raise PackageError(f"archive member is not a regular file: {info.filename}")
                bundle.extractall(work)
        else:
            with tarfile.open(archive, "r:gz") as bundle:
                infos = {}
                for info in bundle.getmembers():
                    if info.issym() or info.islnk() or info.isdev():
                        raise PackageError(f"refusing special archive member: {info.name}")
                    if info.isdir():
                        if (info.mode & 0o777) != 0o755:
                            raise PackageError(f"directory mode is not 0755: {info.name}")
                        continue
                    if not info.isfile():
                        raise PackageError(f"archive member is not a regular file: {info.name}")
                    infos[info.name] = info
                safe_extract(bundle, work)
        prefix = spec["root"] + "/"
        actual = {}
        for name, info in infos.items():
            if not name.startswith(prefix) or name == prefix:
                raise PackageError(f"unexpected archive member: {name}")
            rel = name[len(prefix):]
            actual[rel] = info
        expected = set(spec["modes"])
        if set(actual) != expected:
            raise PackageError(f"{spec['archive']} files {sorted(actual)} != {sorted(expected)}")
        root = work / spec["root"]
        for rel, info in actual.items():
            if member_mode(spec, rel, info) != spec["modes"][rel]:
                raise PackageError(
                    f"{rel}: mode {member_mode(spec, rel, info):04o}, expected {spec['modes'][rel]:04o}"
                )
            extracted = root / rel
            if extracted.is_symlink() or not extracted.is_file():
                raise PackageError(f"unpacked path is not a regular file: {rel}")
            if spec["kind"] == "tar" and (extracted.stat().st_mode & 0o777) != spec["modes"][rel]:
                raise PackageError(f"unpacked mode differs for {rel}")
        sums = parse_sums((root / spec["sum_rel"]).read_text(encoding="ascii"))
        if set(sums) != expected - {spec["sum_rel"]}:
            raise PackageError(f"checksum manifest does not match the package files: {sorted(sums)}")
        for rel, digest in sums.items():
            if sha256(root / rel) != digest:
                raise PackageError(f"checksum mismatch: {rel}")
        digest = ",".join(sha256(root / rel) for rel in spec["engines"])
        app = (root / spec["app_rel"]).read_bytes()
        retained = digest.encode("ascii") in app
        print(f"digest retained in {spec['archive']} {spec['app_rel']}: {str(retained).lower()}")
        if not retained:
            raise PackageError(
                f"application does not contain the shipped engine digest: {spec['app_rel']}"
            )
        readme_rel = "Contents/Resources/README.txt" if spec["goos"] == "darwin" else "README.txt"
        readme_text = (root / readme_rel).read_text(encoding="utf-8")
        if f"bundleSHA256: {digest}" not in readme_text:
            raise PackageError("README digest does not match the shipped engine bytes")
        if f"Build commit: {head}" not in readme_text:
            raise PackageError("README build commit does not match this worktree")
        if f"-buildid= -X {LINKER}={digest}" not in readme_text:
            raise PackageError("README linker line does not match the shipped engine bytes")
        for rel, want_dll in spec["engine_dll"].items():
            kind = check_binary(root / rel, spec["goos"], want_dll)
            print(f"arch {spec['archive']} {rel} {kind}")
        for rel in spec["licenses"]:
            size = (root / rel).stat().st_size
            if size <= 0:
                raise PackageError(f"empty license: {rel}")
            print(f"license {spec['archive']} {rel} {size} {sha256(root / rel)}")
        if spec["goos"] == "windows":
            app_dir = (root / spec["app_rel"]).parent
            if not (app_dir / "7z.exe").is_file() or not (app_dir / "7z.dll").is_file():
                raise PackageError("Windows engine files are not beside the application")
        if spec["goos"] == "darwin":
            app_dir = (root / spec["app_rel"]).parent
            if (app_dir / "7zz").resolve().parent != app_dir.resolve():
                raise PackageError("macOS 7zz is not in Contents/MacOS")
            version = require_bundle_version((root / "Contents/Info.plist").read_bytes())
            print(f"bundle version {spec['archive']} CFBundleVersion {version}")
            if "ditto -c -k --keepParent MyGo7z.app MyGo7z.zip" not in readme_text:
                raise PackageError("macOS README does not make the notarization ZIP with ditto")
            if "xcrun notarytool submit MyGo7z.zip" not in readme_text or "tar.gz" in readme_text.split("notarytool submit", 1)[-1].splitlines()[0]:
                raise PackageError("macOS README does not submit the ditto ZIP")
        print(f"checked {spec['archive']} digest {digest}")
        return root, digest


def record_signing(app, note):
    before = {path.relative_to(app).as_posix(): sha256(path) for path in app.rglob("*") if path.is_file()}
    completed = subprocess.run(
        ["sh", "scripts/sign-macos.sh", str(app)],
        cwd=ROOT, text=True, capture_output=True,
    )
    after = {path.relative_to(app).as_posix(): sha256(path) for path in app.rglob("*") if path.is_file()}
    if before != after:
        raise PackageError("sign-macos.sh changed the unsigned app while recording the blocker")
    text = (completed.stderr or "") + (completed.stdout or "")
    note.write_text(text, encoding="utf-8")
    if completed.returncode == 0:
        raise PackageError("sign-macos.sh reported success; this host must not produce a signed app")
    if completed.returncode != 2 or "This host cannot sign or notarize" not in text:
        raise PackageError(f"sign-macos.sh did not record the expected blocker:\n{text}")
    if "codesign: absent" not in text:
        raise PackageError("signing note is missing the host blocker")
    submit_lines = [line for line in text.splitlines() if "notarytool submit" in line]
    expected_submit = '  xcrun notarytool submit MyGo7z.zip --keychain-profile "<profile>" --wait'
    if submit_lines != [expected_submit]:
        raise PackageError(
            "signing note must submit the ditto ZIP and must not submit the local tar.gz:\n"
            + "\n".join(submit_lines)
        )
    for needle in (
        "ditto -c -k --keepParent MyGo7z.app MyGo7z.zip",
        "Confirm the submit result is Accepted",
        "xcrun stapler staple MyGo7z.app",
        "xcrun stapler validate MyGo7z.app",
        "codesign --verify --strict --verbose=2 MyGo7z.app",
    ):
        if needle not in text:
            raise PackageError(f"signing note is missing {needle}")
    print(f"recorded unsigned macOS blocker at {note}")


def build_all():
    go = require_go()
    head = git_head()
    when = git_time()
    print(f"Go: {go}")
    print(f"HEAD: {head}")
    staging = DIST / f".package-t6-{os.getpid()}"
    published = []
    try:
        if staging.exists():
            shutil.rmtree(staging)
        staging.mkdir(parents=True)
        built = []
        for spec in TARGETS:
            fetch_dir = staging / "fetch" / f"{spec['goos']}-{spec['goarch']}"
            fetch_engine(spec["goos"], spec["goarch"], fetch_dir)
            digest = ",".join(sha256(fetch_dir / Path(rel).name) for rel in spec["engines"])
            app_path = staging / "app" / spec["app_rel"]
            ldflags = build_app(spec["goos"], spec["goarch"], app_path, digest, when)
            print(f"linked {spec['goos']}/{spec['goarch']} -ldflags {ldflags}")
            tree, shipped = assemble(spec, fetch_dir, app_path, head, when)
            if shipped != digest:
                raise PackageError("shipped engine digest changed while assembling the package")
            archive = staging / spec["archive"]
            pack(spec, tree, archive, when)
            inspect(archive, spec, head)
            built.append(archive)
        for archive in built:
            target = DIST / archive.name
            partial = DIST / (archive.name + ".partial")
            if partial.exists():
                partial.unlink()
            os.replace(archive, target)
            published.append(target)
            print(f"package {target} {sha256(target)}")
        # Re-open the darwin tree from the published archive so the signing
        # note is about the bytes that were actually packed.
        with tempfile.TemporaryDirectory(prefix=".sign-note-", dir=staging) as note_dir:
            note_dir = Path(note_dir)
            with tarfile.open(DIST / "mygo7z-darwin-arm64.tar.gz", "r:gz") as bundle:
                bundle.extractall(note_dir, filter="data")
            record_signing(note_dir / "MyGo7z.app", DIST / "mygo7z-darwin-arm64.signing.txt")
    except Exception:
        for path in published:
            path.unlink(missing_ok=True)
        note = DIST / "mygo7z-darwin-arm64.signing.txt"
        if note.exists():
            note.unlink()
        raise
    finally:
        shutil.rmtree(staging, ignore_errors=True)
    print("packages ready")


def check_existing():
    head = git_head()
    missing = [name for name in ARCHIVE_NAMES if not (DIST / name).is_file()]
    if missing:
        raise PackageError("missing packages: " + ", ".join(missing))
    by_name = {spec["archive"]: spec for spec in TARGETS}
    for name in ARCHIVE_NAMES:
        inspect(DIST / name, by_name[name], head)
        print(f"package {DIST / name} {sha256(DIST / name)}")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="check dist packages without rebuilding")
    args = parser.parse_args()
    try:
        if args.check:
            check_existing()
        else:
            build_all()
    except (OSError, PackageError, tarfile.TarError, zipfile.BadZipFile, subprocess.SubprocessError) as error:
        print(f"package-t6: {error}", file=sys.stderr)
        return 1
    except KeyboardInterrupt:
        print("package-t6: interrupted", file=sys.stderr)
        return 130
    return 0


if __name__ == "__main__":
    sys.exit(main())
