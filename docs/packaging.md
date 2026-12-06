# MyGo7z packaging

`sh scripts/package-t6.sh` builds three local packages from the repository root:

- `dist/mygo7z-windows-amd64.zip`
- `dist/mygo7z-linux-arm64.tar.gz`
- `dist/mygo7z-darwin-arm64.tar.gz`, which contains `MyGo7z.app`

Check those archives again without rebuilding:

```sh
sh scripts/package-t6.sh --check
```

The command uses Go `1.27.3` at `/data/work/mygo7z-t0-desktop/go/bin` when that
binary is present, `CGO_ENABLED=0`, `GOFLAGS=-mod=readonly`, and `GOTOOLCHAIN=local`. It calls
`scripts/fetch-engine.py` for each target. That fetcher checks
`assets/engine/SHA256SUMS` before it unpacks the pinned 7-Zip 26.06 release.
There is no side cache. A failed fetch or compile is retried once, then the
command stops and removes its staging directory and any package it already
published in that run.

Each app is built with `-trimpath` and:

```text
-ldflags "-buildid= -X github.com/r404r/mygo7z/internal/engine.bundleSHA256=<hex>[,<hex>]"
```

The digest is lowercase SHA-256 of the final engine bytes in the package.
Windows is `7z.exe`, then `7z.dll`. Linux and macOS are `7zz`. The same value
is written on the `bundleSHA256:` line in the package README. The build prints
the linker command from `go build -n` and requires that exact `-X` argument.
The application declares `internal/engine.bundleSHA256`. The package check
fails when that digest is absent from the application binary. On startup the
application checks those engine files before it runs 7-Zip.

Go application binaries are not claimed to be bit-identical across machines.
The engine bytes come from the pinned release archives. Archive member times
use the packaging commit timestamp.

## Package contents

Windows, under `mygo7z-windows-amd64/`:

| File | Mode | Role |
| --- | --- | --- |
| `mygo7z.exe` | 0644 | Windows AMD64 application |
| `7z.exe` | 0644 | Engine, same directory as the application |
| `7z.dll` | 0644 | Engine library, same directory as the application |
| `License.txt` | 0644 | 7-Zip license from the pinned engine |
| `copying.txt` | 0644 | 7-Zip copying text from the pinned engine |
| `README.txt` | 0644 | Start commands and build identity |
| `SHA256SUMS` | 0644 | SHA-256 of the other files |

Linux, under `mygo7z-linux-arm64/`:

| File | Mode | Role |
| --- | --- | --- |
| `mygo7z` | 0755 | Linux ARM64 application |
| `7zz` | 0755 | Engine beside the application |
| `License.txt` | 0644 | 7-Zip license from the pinned engine |
| `README.txt` | 0644 | Start commands and build identity |
| `SHA256SUMS` | 0644 | SHA-256 of the other files |

macOS, under `MyGo7z.app/`:

| File | Mode | Role |
| --- | --- | --- |
| `Contents/Info.plist` | 0644 | Bundle metadata, identifier `com.r404r.mygo7z` |
| `Contents/PkgInfo` | 0644 | `APPL????` |
| `Contents/MacOS/mygo7z` | 0755 | macOS ARM64 application |
| `Contents/MacOS/7zz` | 0755 | Engine beside the application |
| `Contents/Resources/License.txt` | 0644 | 7-Zip license from the pinned engine |
| `Contents/Resources/README.txt` | 0644 | Start commands and build identity |
| `Contents/Resources/SHA256SUMS` | 0644 | SHA-256 of the other files, paths relative to `MyGo7z.app` |

`CFBundleShortVersionString` is `0.0.0` because this is an unreleased local
package. `CFBundleVersion` is `1.0.0`, one to three period-separated numbers.
Increment that build number before a later distribution. The Git commit stays
on the `Build commit` line in the package README and is not the build number.

## Start

The package `README.txt` is the startup copy. From the unpacked directory:

```sh
./mygo7z
./mygo7z --open archive.7z
./mygo7z --extract-to /path/to/output archive.7z
```

Linux needs a desktop session with GTK 3. On Windows, run `mygo7z.exe` with
the same arguments and keep `7z.exe` and `7z.dll` beside it. On macOS, open
`MyGo7z.app` or run `Contents/MacOS/mygo7z` with the same arguments. The engine
stays in `Contents/MacOS`.

## macOS signing

This Linux host has no `codesign`, no Developer ID, and no `notarytool`. The
cross-built archive stays unsigned. `dist/mygo7z-darwin-arm64.signing.txt` is
the blocker recorded by `scripts/sign-macos.sh`. That note is not inside the
archive. The script does not upload anything.

On an authorized Mac with Go 1.27.3 and a Developer ID Application identity:

```sh
export CODESIGN_IDENTITY="Developer ID Application: Name (TEAMID)"
sh scripts/sign-macos.sh /path/to/MyGo7z.app
```

The script signs `Contents/MacOS/7zz` first, hashes those signed bytes, rebuilds
only `Contents/MacOS/mygo7z` with `-ldflags "-buildid= -X github.com/r404r/mygo7z/internal/engine.bundleSHA256=<that digest>"`,
rewrites the README digest line and `SHA256SUMS`, then signs the outer
`MyGo7z.app`. It stops if the outer signature changes `7zz`. It then runs
`codesign --verify --strict` on the app and on `7zz`.

Notarization is not part of the script. After `MyGo7z.app` is signed, on an
authorized Mac, make a ZIP with `ditto` and submit that ZIP. Do not submit
the local `mygo7z-darwin-arm64.tar.gz`.

```sh
ditto -c -k --keepParent MyGo7z.app MyGo7z.zip
xcrun notarytool submit MyGo7z.zip --keychain-profile "<profile>" --wait
```

Confirm the submit result is Accepted, then attach the ticket and verify the app:

```sh
xcrun stapler staple MyGo7z.app
xcrun stapler validate MyGo7z.app
codesign --verify --strict --verbose=2 MyGo7z.app
```

If the ZIP is distributed, rebuild it from the stapled app:

```sh
ditto -c -k --keepParent MyGo7z.app MyGo7z.zip
```

Windows Authenticode signing is not run. It waits with the deferred
on-device Windows check.
