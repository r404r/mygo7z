# Native 7-Zip captures

Each platform directory contains byte-for-byte captures from its pinned
7-Zip build. Keep the original stdout and stderr files, including empty
streams, terminal control bytes and line endings. `commands.txt` records the
commands run with the input fixtures from the MyGo7z T2 capture kit.
`exit-codes.txt` records the process exit codes. `SHA256SUMS` covers the
capture files and the assertions for that platform.

Run the replay tests with:

```sh
CGO_ENABLED=0 go test -count=1 -v ./internal/engine -run '^TestGoldenCaptures$'
```

The same tests replay each platform's captured bytes on the test host.
`expect.json` records the listing entries and selected technical properties,
the sequence of numeric progress callbacks, and the exact diagnostic stream
after removing terminal progress and normalizing line endings. Exit-code
assertions use the numeric code.

T2 acceptance requires native captures and passing replay tests for
`linux-arm64`, `windows-amd64` and `darwin-arm64`. The Linux and macOS capture
directories are required by the replay tests. The Windows subtest is skipped
until its capture directory is added with the same layout, including the
version stdout and stderr, platform identification, engine and input
checksums, and its own `expect.json`.
