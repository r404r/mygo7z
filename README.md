# MyGo7z

MyGo7z is a desktop archive utility proof of concept. The T0 build opens one
native MyGo window. The entry point parses `--open <archive>` and
`--extract-to <dir> <archive>` for future archive actions.

## Toolchain

- Go 1.27.3, as used for the T0 builds. Use the matching host archive from the
  [official Go downloads](https://go.dev/dl/#go1.27.3) and put its `bin` directory
  on `PATH`.
- [MyGo v0.11.1](https://github.com/egoist/mygo/releases/tag/v0.11.1), pinned in
  `go.mod`. The desktop builds use `CGO_ENABLED=0`.
- Python 3 and a POSIX shell for the combined engine fetch and build.

## Build T0

From the repository root, run `sh scripts/build-t0.sh` to build all three
targets, or `sh scripts/build-t0.sh linux arm64` for a single target. The script
calls `python3 scripts/fetch-engine.py GOOS GOARCH DESTDIR` before building each
executable. The fetcher uses `assets/engine/SHA256SUMS` to verify the pinned
engine downloads.

| Target | Application | Engine alongside the application |
| --- | --- | --- |
| Windows x64 | `dist/windows-amd64/mygo7z.exe` | `7z.exe`, `7z.dll` |
| Linux ARM64 | `dist/linux-arm64/mygo7z` | `7zz` |
| macOS ARM64 | `dist/darwin-arm64/mygo7z` | `7zz` |

The output directories are ignored by Git. To build the window executable on
its own, run the matching Go command:

```sh
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -o dist/windows-amd64/mygo7z.exe ./cmd/app
GOOS=linux GOARCH=arm64 CGO_ENABLED=0 go build -o dist/linux-arm64/mygo7z ./cmd/app
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -o dist/darwin-arm64/mygo7z ./cmd/app
```

Launch the executable on its matching OS and architecture to check that the
`MyGo7z` window opens. On Linux ARM64, run `./dist/linux-arm64/mygo7z` from the
repository root in a desktop session with GTK 3, as described in the
[MyGo setup guide](https://github.com/egoist/mygo/blob/v0.11.1/docs/getting-started.md#install).

## Boundaries

The entry point calls `internal/ui`, which owns all MyGo imports. `internal/core`
and `internal/engine` are package skeletons for the Core and EngineRunner layers.
