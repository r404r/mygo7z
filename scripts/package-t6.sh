#!/bin/sh
# Build the three local MyGo7z packages, or check archives already in dist/.
set -eu
cd "$(dirname "$0")/.."
exec python3 scripts/package-t6.py "$@"
