#!/bin/sh
# Reproducible macOS signing entry. This does not notarize or upload.
#
# Order, once a Developer ID and an authorized Mac are available:
#   1. Sign the nested Contents/MacOS/7zz.
#   2. SHA-256 those signed bytes.
#   3. Rebuild only Contents/MacOS/mygo7z with that digest and refresh the
#      package manifest. Leave the signed 7zz in place.
#   4. Sign the outer MyGo7z.app.
#   5. Verify the signatures and that step 4 did not change 7zz.
#   6. On a separate authorization, ditto a ZIP of the signed app, submit
#      that ZIP, and after Accepted staple and validate the app. Rebuild
#      the ZIP from the stapled app if the ZIP is distributed.
#      Do not submit the local tar.gz. This script does not run that step.
#
# Usage:
#   CODESIGN_IDENTITY="Developer ID Application: Name (TEAMID)" \
#     sh scripts/sign-macos.sh /path/to/MyGo7z.app
set -eu

APP=${1:-}
IDENTITY=${CODESIGN_IDENTITY:-}

blocked() {
    printf '%s\n' "$1" >&2
    printf 'host: %s %s\n' "$(uname -s)" "$(uname -m)" >&2
    if command -v codesign >/dev/null 2>&1; then
        printf 'codesign: %s\n' "$(command -v codesign)" >&2
    else
        printf 'codesign: absent\n' >&2
    fi
    if command -v xcrun >/dev/null 2>&1; then
        printf 'xcrun: %s\n' "$(command -v xcrun)" >&2
    else
        printf 'xcrun: absent\n' >&2
    fi
    if [ -n "$IDENTITY" ]; then
        printf 'CODESIGN_IDENTITY: set\n' >&2
    else
        printf 'CODESIGN_IDENTITY: unset\n' >&2
    fi
    cat >&2 <<'EOF'
This host cannot sign or notarize the macOS package.
Notarization was not run. There is no Developer ID, no authorized Mac, and no notarytool entry on this build host. Do not upload the archive.

On an authorized Mac, from the repository root, with Go 1.27.3 on PATH:

  export CODESIGN_IDENTITY="Developer ID Application: Name (TEAMID)"
  sh scripts/sign-macos.sh /path/to/MyGo7z.app

That command runs, in order:

  codesign --force --sign "$CODESIGN_IDENTITY" --timestamp --options runtime \
    MyGo7z.app/Contents/MacOS/7zz
  digest=$(shasum -a 256 MyGo7z.app/Contents/MacOS/7zz | awk '{print $1}')
  GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local \
    go build -trimpath \
    -ldflags "-buildid= -X github.com/r404r/mygo7z/internal/engine.bundleSHA256=$digest" \
    -o MyGo7z.app/Contents/MacOS/mygo7z ./cmd/app
  # Rewrite the bundleSHA256 line and Contents/Resources/SHA256SUMS, then:
  codesign --force --sign "$CODESIGN_IDENTITY" --timestamp --options runtime \
    MyGo7z.app
  shasum -a 256 MyGo7z.app/Contents/MacOS/7zz
  codesign --verify --strict --verbose=2 MyGo7z.app
  codesign --verify --strict --verbose=2 MyGo7z.app/Contents/MacOS/7zz

The outer signature must not change 7zz. If it does, the linked digest is stale and the script stops.
CFBundleVersion in this local package is 1.0.0. Increment that build number before a later distribution. The Git commit stays on the Build commit line in the package README.
Notarization stays outside this script. After MyGo7z.app is signed, on an authorized Mac:

  ditto -c -k --keepParent MyGo7z.app MyGo7z.zip
  xcrun notarytool submit MyGo7z.zip --keychain-profile "<profile>" --wait

Confirm the submit result is Accepted, then attach the ticket and verify the app:

  xcrun stapler staple MyGo7z.app
  xcrun stapler validate MyGo7z.app
  codesign --verify --strict --verbose=2 MyGo7z.app

If the ZIP is distributed, rebuild it from the stapled app:

  ditto -c -k --keepParent MyGo7z.app MyGo7z.zip

Do not submit the local tar.gz. This build did not sign, notarize, or upload.
EOF
    exit 2
}

if [ -n "${NOTARIZE:-}" ]; then
    printf 'Notarization upload is not authorized. This script will not submit the app.\n' >&2
    exit 2
fi
if ! command -v codesign >/dev/null 2>&1; then
    blocked "codesign is not installed."
fi
if [ "$(uname -s)" != "Darwin" ]; then
    blocked "Host is $(uname -s) $(uname -m), not macOS."
fi
if [ -z "$IDENTITY" ]; then
    blocked "CODESIGN_IDENTITY is empty. A Developer ID Application identity is required."
fi
if [ -z "$APP" ] || [ ! -d "$APP/Contents/MacOS" ] || [ ! -f "$APP/Contents/MacOS/7zz" ]; then
    printf 'Usage: CODESIGN_IDENTITY="Developer ID Application: Name (TEAMID)" sh scripts/sign-macos.sh /path/to/MyGo7z.app\n' >&2
    exit 2
fi

ROOT=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
if [ -x /data/work/mygo7z-t0-desktop/go/bin/go ]; then
    GO=/data/work/mygo7z-t0-desktop/go/bin/go
elif command -v go >/dev/null 2>&1; then
    GO=$(command -v go)
else
    printf 'Go 1.27.3 is required to rebuild the app after hashing the signed engine.\n' >&2
    exit 1
fi
case "$("$GO" version 2>/dev/null || true)" in
    *"go1.27.3 "*) ;;
    *) printf 'Go 1.27.3 is required, found: %s\n' "$("$GO" version 2>&1 || true)" >&2; exit 1 ;;
esac

APP=$(CDPATH= cd -- "$APP" && pwd)
codesign --force --sign "$IDENTITY" --timestamp --options runtime "$APP/Contents/MacOS/7zz"
digest=$(shasum -a 256 "$APP/Contents/MacOS/7zz" | awk '{print $1}')
if ! printf '%s\n' "$digest" | grep -q '^[0-9a-f]\{64\}$'; then
    printf 'Signed 7zz digest is not 64 lowercase hex digits: %s\n' "$digest" >&2
    exit 1
fi

built=$(mktemp "${TMPDIR:-/tmp}/mygo7z-sign.XXXXXX")
trap 'rm -f "$built"' EXIT INT HUP TERM
(
    cd "$ROOT"
    GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 GOFLAGS=-mod=readonly GOTOOLCHAIN=local \
        "$GO" build -trimpath \
        -ldflags "-buildid= -X github.com/r404r/mygo7z/internal/engine.bundleSHA256=$digest" \
        -o "$built" ./cmd/app
)
mv "$built" "$APP/Contents/MacOS/mygo7z"
trap - EXIT INT HUP TERM
chmod 755 "$APP/Contents/MacOS/mygo7z"

readme=$APP/Contents/Resources/README.txt
sums=$APP/Contents/Resources/SHA256SUMS
if [ ! -f "$readme" ] || [ ! -f "$sums" ]; then
    printf 'The app is missing README.txt or SHA256SUMS under Contents/Resources.\n' >&2
    exit 1
fi
readme_tmp=$(mktemp "${TMPDIR:-/tmp}/mygo7z-readme.XXXXXX")
awk -v digest="$digest" 'BEGIN { found = 0 } /^bundleSHA256: / { print "bundleSHA256: " digest; found = 1; next } { print } END { if (!found) exit 3 }' "$readme" >"$readme_tmp" || {
    rm -f "$readme_tmp"
    printf 'README.txt has no bundleSHA256 line to replace.\n' >&2
    exit 1
}
mv "$readme_tmp" "$readme"
chmod 644 "$readme"

sums_tmp=$(mktemp "${TMPDIR:-/tmp}/mygo7z-sums.XXXXXX")
(
    cd "$APP"
    find . -type f ! -name SHA256SUMS -print | sed 's|^\./||' | LC_ALL=C sort | while IFS= read -r rel; do
        shasum -a 256 "$rel"
    done
) >"$sums_tmp"
mv "$sums_tmp" "$sums"
chmod 644 "$sums"

before=$(shasum -a 256 "$APP/Contents/MacOS/7zz" | awk '{print $1}')
codesign --force --sign "$IDENTITY" --timestamp --options runtime "$APP"
after=$(shasum -a 256 "$APP/Contents/MacOS/7zz" | awk '{print $1}')
if [ "$before" != "$after" ] || [ "$after" != "$digest" ]; then
    printf 'Outer signature changed 7zz. Linked digest %s, bytes now %s. Stop.\n' "$digest" "$after" >&2
    exit 1
fi
codesign --verify --strict --verbose=2 "$APP"
codesign --verify --strict --verbose=2 "$APP/Contents/MacOS/7zz"
printf 'Signed MyGo7z.app. Nested 7zz digest %s was unchanged by the outer signature.\n' "$digest"
