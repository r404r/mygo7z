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
    GOOS="$target_os" GOARCH="$target_arch" CGO_ENABLED=0 \
        go build -o "$target_dir/$executable" ./cmd/app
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
