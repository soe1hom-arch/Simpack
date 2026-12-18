## Changelog & What's New

## Changelog

### - 2026-12-18
#### Added
- `lpmake`-style super image packing via `--pack` and `--pack-sparse` (`pack.go`).
- Configurable super image parameters: `--device-size`, `--metadata-size`, `--slots`, and `--group`.

### - 2026-12-18
#### Added
- `img2simg`-style raw-to-sparse conversion via `--to-sparse` and `--block-size`.
- Sparse CRC32 chunk verification via `--verify-crc`.
- Multi-slot LP metadata support (`--slot 0`, `--slot 1`, `--slot all`).
- Partition filtering via `-p` / `--partition` (comma-separated or repeatable).
- Metadata inspection export via `--dump` (JSON).
- Multi-device `super` support via `--device` and positional arguments.
- Streaming stdin/stdout (`-`) support for sparse/raw conversion.
- Unit tests in `simpack_test.go`.
- Multi-OS GitHub Actions build and release workflow (Linux, Android, Windows, macOS).

#### Fixed
- 32-bit integer overflow when formatting `SparseHeaderMagic` on `GOARCH=arm` / `386`.
- Overlap offset calculation in `SuperImage.scanRegion`.
- Proper `defer sr.Close()` file handle cleanup in `main.go`.
