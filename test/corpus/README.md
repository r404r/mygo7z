# T5 archive interop corpus

The 20 recipes in [cases.json](cases.json) generate ordinary synthetic files.
Go 1.27.3 and a local bundle with locked 7-Zip 26.06 are sufficient. Run
from the repository root. Put generated data outside the worktree. On the
shared Linux host, use a new directory below `/data/work/`.

```bash
export PATH="/data/work/mygo7z-t0-desktop/go/bin:$PATH"
export CGO_ENABLED=0
bundle=/data/work/mygo7z/dist/linux-arm64
run_root=$(mktemp -d /data/work/mygo7z-t5-run.XXXXXXXX)
go run ./test/corpus run "$bundle" "$run_root/interop"
```

The command generates the inputs, uses the official CLI to produce
the inbound archives, and checks the official CLI's own test and
extraction as a control. MyGo7z Core then extracts those same archives
with default limits. In the other direction Core creates 7z or ZIP and
the official CLI tests and extracts it. Every extraction is checked
against the complete original tree, including relative paths, empty
directories, file sizes and SHA-256 hashes. For tar.gz, the official
control verifies the gzip layer and then tests and extracts the inner
TAR. The Core comparison uses the original source tree as its target.

Use one or more case IDs after the output directory to rerun selected
cases. Each run needs a new output directory. A single failed case
leaves its evidence and the harness continues the remaining cases.
The executable returns 0 for a clean run, 1 for failed interop and 2
for invalid arguments or setup errors.

```bash
go run ./test/corpus run "$bundle" "$run_root/repro" \
  06-volume-set 17-targz-empty
```

Core applies the same extraction preflight and publication rules to the
snapshot of a `.7z.001` set and to the inner TAR of a `.tar.gz` or `.tgz`.
Select the first 7z volume and keep its contiguous, consistently named
regular siblings beside it. The snapshot checks the whole set against the
7z header and allows up to 100,000 volumes. For tar.gz, the hard byte limit
also bounds the private inner TAR, including its framing. Available space
must cover this TAR and the staged files. The destination receives only the
inner tree.

On Linux ARM64, run focused checks for these extraction paths with the
same bundle:

```bash
MYGO7Z_TEST_BUNDLE="$bundle" go test -count=1 -v \
  ./internal/core ./internal/engine -run '^(TestNativeT5|TestSplitSnapshot)'
```

`environment.json` records the recipe, host, Go version and engine
binary hash. `results.json` records the control and both directions
per case, including archive types, actual methods, solid state, ZIP
filename flags, gzip compression method byte, and volume file hashes
where applicable. Each case's `evidence/` directory has command
arguments, output and exit codes, Core requests and outcomes, and
source and extracted tree manifests. The official CLI command records
redact the argument for the sole encrypted fixture. The synthetic
fixture password is `mygo7z-t5-fixture-only`.

The inbound counts are 7 7z, 5 ZIP, 4 TAR and 4 tar.gz. Method coverage
includes LZMA, LZMA2, PPMd, BZip2 and Deflate, plus a ZIP Store case.
The recipes also cover solid and non-solid archives, encrypted headers,
a multi-volume set, empty directories, a zero-length file, Unicode and
space-containing names, deep nesting, and a 239-byte filename. Data
includes text, binary, a generated JPEG, zero bytes and seeded
pseudo-random bytes. The output direction reuses the same source
trees under the product's 7z and ZIP creation contract.

## Separate 1 GiB input

The generator streams one file in 1 MiB blocks. It writes exactly
1,073,741,824 bytes from Go's ChaCha8 generator seeded with SHA-256
of the UTF-8 text `MyGo7z/T5/performance/v1`. The versioned seed,
algorithm and length define the input. Generation uses an exclusive
create, so choose a path that does not exist. The expected SHA-256 is
`a375a4c39f6598a0c57b59885821b6cec2917a4792388fe7a85cc34c77405872`.

```bash
go run ./test/corpus large "$run_root/data-a.bin"
go run ./test/corpus large "$run_root/data-b.bin"
wc -c "$run_root/data-a.bin" "$run_root/data-b.bin"
sha256sum "$run_root/data-a.bin" "$run_root/data-b.bin"
cmp "$run_root/data-a.bin" "$run_root/data-b.bin"
```

Native tests and cross-compilation answer different questions. On a Mac
or Windows test machine, point the harness at that platform's locked
bundle and capture the same evidence in a new output directory.
