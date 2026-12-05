# 7-Zip engine assets

Run the fetcher with Python 3.8 or later. Keep the script and the checksum
manifest at their repository-relative paths. The destination can be new or
an existing packaging directory. Repeating the command with the same engine
files is safe. A differing file at an output path makes the command fail.

```sh
python3 scripts/fetch-engine.py windows amd64 DESTDIR
python3 scripts/fetch-engine.py linux arm64 DESTDIR
python3 scripts/fetch-engine.py darwin arm64 DESTDIR
```

Choose a separate destination for each target. The script verifies the
release archive against [SHA256SUMS](SHA256SUMS) before opening it. The
hashes come from the GitHub Releases asset metadata. The Windows ZIP
hash also matches the [fork's published checksum file](https://github.com/r404r/7zip/releases/download/26.06-fork.1/SHA256SUMS.txt).

| Target | Pinned release asset | Installed files |
| --- | --- | --- |
| Windows AMD64 | [r404r/7zip 26.06-fork.1 portable x64](https://github.com/r404r/7zip/releases/download/26.06-fork.1/7zip-fork-26.06-fork.1-portable-x64.zip) | `7z.exe`, `7z.dll`, `License.txt`, `copying.txt` |
| Linux ARM64 | [ip7z/7zip 26.06 Linux ARM64](https://github.com/ip7z/7zip/releases/download/26.06/7z2606-linux-arm64.tar.xz) | `7zz`, `License.txt` |
| macOS ARM64 | [ip7z/7zip 26.06 Mac ARM64](https://github.com/ip7z/7zip/releases/download/26.06/7z2606-mac.tar.xz) | `7zz`, `License.txt` |

The macOS asset has an unqualified filename. Its `7zz` is a single-architecture
ARM64 Mach-O executable.

Keep the supplied license files with the engine when packaging. The
corresponding source is available from the [Windows fork tag](https://github.com/r404r/7zip/tree/26.06-fork.1)
and the [upstream tag](https://github.com/ip7z/7zip/tree/26.06).
