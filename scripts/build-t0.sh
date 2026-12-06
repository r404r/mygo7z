#!/bin/sh
set -eu

cd "$(dirname "$0")/.."

build_target() {
    target_os=$1
    target_arch=$2
    case "$target_os/$target_arch" in
        windows/amd64) executable=mygo7z.exe ;;
        linux/arm64|darwin/arm64) executable=mygo7z ;;
        *) printf 'Unsupported T0 target %s/%s\n' "$target_os" "$target_arch" >&2; exit 2 ;;
    esac

    target_dir="dist/$target_os-$target_arch"
    mkdir -p "$target_dir"
    python3 scripts/fetch-engine.py "$target_os" "$target_arch" "$target_dir"
    bundle_digests=$(python3 - "$target_dir" "$target_os" <<'PY'
import hashlib
from pathlib import Path
import sys

directory = Path(sys.argv[1])
names = ("7z.exe", "7z.dll") if sys.argv[2] == "windows" else ("7zz",)
print(",".join(hashlib.sha256((directory / name).read_bytes()).hexdigest() for name in names))
PY
    )
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
        go build -ldflags "-X github.com/r404r/mygo7z/internal/engine.bundleSHA256=$bundle_digests" \
        -o "$target_dir/$executable" ./cmd/app
    printf 'Built %s\n' "$target_dir/$executable"
}

case $# in
    0)
        build_target windows amd64
        build_target linux arm64
        build_target darwin arm64
        ;;
    2) build_target "$1" "$2" ;;
    *) printf 'Usage: %s [GOOS GOARCH]\n' "$0" >&2; exit 2 ;;
esac
