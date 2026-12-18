# simpack

Single pure-Go CLI combining `simg2img`, `img2simg`, `lpunpack`, and `lpmake` for Android sparse images and `super.img` logical partitions.


Extract partitions from Android sparse `super.img` **on the fly** — without writing an intermediate raw file to disk

Download pre-built binaries from [GitHub Releases](https://github.com/soe1hom-arch/simpack/releases).

## Features

- **On-the-fly extraction** — indexes sparse chunks (`RAW`, `FILL`, `DONTCARE`, `CRC32`) in memory and extracts LP partitions without writing an intermediate raw `super.img`.
- **Slot & partition control** — inspect or extract `--slot 0`, `1`, or `all`, and filter with `-p` / `--partition`.
- **Metadata export** — dump geometry, slots, and partition layouts as JSON with `--dump`.
- **Format conversion** — convert sparse-to-raw (`--to-raw`) with optional `--verify-crc`, raw-to-sparse (`--to-sparse`), and stream with `-`.
- **Super packing** — build raw or sparse `super.img` images from `.img` files using `--pack` and `--pack-sparse`.
- **Multi-device support** — pass split `super` images as positional arguments or via `--device`.

## Usage

```text
simpack [options] <super.img> [extra_super_parts...]
simpack --to-raw [options] <sparse.img|-> [output_raw|-]
simpack --to-sparse [options] <raw.img> [output_sparse|-]
simpack --pack [options] <parts_dir> [output_super.img]

```

## What simpack Can Do


- Replaces `simg2img` (`--to-raw` / `--raw`), `img2simg` (`--to-sparse`), `lpunpack` (extract, `-l`, `--dump`, `--slot`, `-p`), and `lpmake` (`--pack`, `--pack-sparse`) in a single pure-Go binary with no CGO requirement.
- Reads and extracts Android sparse `super.img` on the fly via `SparseReaderAt` without materializing an intermediate raw file on disk.
- Parses AOSP `liblp` metadata (v10.0–v10.2) with geometry scan fallback and primary/backup slot recovery.
- Handles `RAW`, `FILL`, `DONTCARE`, and `CRC32` sparse chunks, plus `LINEAR` and `ZERO` LP extents.
- Supports stdin/stdout (`-`) piping for conversion workflows and multi-file/multi-device `super` images.
- Cross-compiles for Linux (`amd64`, `arm64`, `386`, `arm`), Android (`arm64`), Windows (`amd64`, `arm64`, `386`), and macOS (`amd64`, `arm64`).


## Usage Examples

```
# Extract slot 0 partitions to super.parts/
simpack super.ioutpu

# Extract all slots with verbose output. 
simpack --slot all -v -o parts/ super.img

# List slot 1 partitions filtered by name. 
simpack -l --slot 1 -p system_b,vendor_b super.img

# Export LP metadata as JSON. 
simpack --dump super.img > lp.json

# Convert sparse to raw with CRC32 check. 
simpack --to-raw --verify-crc system.img system.raw.img

# Convert raw to sparse. 
simpack --to-sparse system.raw.img system.sparse.img

# Pack super.parts/*.img into a sparse super image
simpack --pack --pack-sparse -v -o super_new.img super.parts/

```

### Options

| Flag | Description |
|------|-------------|
| `-o`, `-output <path>` | Output directory or output file |
| `-v`, `-verbose` | Show detailed progress and metadata info |
| `-l`, `-list` | List partitions and exit without extracting |
| `--dump` | Dump LP metadata as JSON |
| `--slot <0\|1\|all>` | Select LP slot to inspect or extract (default: `0`) |
| `-p`, `--partition <list>` | Filter partitions by name (comma-separated or repeatable) |
| `--device <path>` | Additional `super` block device image |
| `--to-raw`, `--raw` | Convert sparse image to raw (`simg2img` mode) |
| `--to-sparse` | Convert raw image to sparse (`img2simg` mode) |
| `--block-size <bytes>` | Sparse block size for `--to-sparse` / `--pack-sparse` (default: `4096`) |
| `--verify-crc` | Verify sparse `CRC32` chunks |
| `--pack` | Pack `.img` files from a directory into `super.img` (`lpmake` mode) |
| `--pack-sparse` | Output sparse `super.img` when used with `--pack` |
| `--device-size <bytes>` | Target `super` image size for `--pack` (`0` = auto) |
| `--metadata-size <bytes>` | LP metadata slot size for `--pack` (default: `65536`) |
| `--slots <count>` | LP metadata slot count for `--pack` (default: `2`) |
| `--group <name>` | LP partition group name for `--pack` (default: `main`) |
| `-version` | Show version and exit |


## Build & Tests

```bash
git clone https://github.com/soe1hom-arch/simpack.git
cd simpack

go test -v ./...
go build -trimpath -ldflags="-s -w" -o simpack .

# Cross-compile example (Android ARM64)
CGO_ENABLED=0 GOOS=android GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o simpack-android-arm64 .
```

## How it works

1. **Auto-detect** — checks whether an input is sparse (`0xED26FF3A`) or raw.
2. **On-the-fly de-sparse** — builds an in-memory chunk index via `SparseReaderAt` so reads and partition extraction do not require writing an intermediate raw `super.img` to disk.
3. **Parse LP metadata** — reads geometry and partition tables (AOSP `liblp` v10.0–v10.2), with geometry scan fallback and primary/backup slot recovery.
4. **Direct extraction & packing** — copies `LINEAR` extents with `io.SectionReader`, materializes `ZERO` extents as zero-filled ranges, supports multi-device `super` images, and assembles new raw or sparse `super.img` images in `--pack` mode.

### Supported formats

- **Input**: Android sparse or raw images (`system.img`, `vendor.img`, `product.img`, `super.img`, and split `super` devices), plus directories of `.img` files for `--pack`.
- **Output**: Individual `.img` files per partition (slot-suffixed with `_a` or `_b` when applicable), raw or sparse converted images, JSON metadata dumps (`--dump`), and packed `super.img` files.

> Only slot 0 (typically the active `_a` slot) is extracted by default.
> Partitions with the `slot_suffixed` attribute automatically get `_a` appended.

### Output directory

By default the output directory is the input filename without extension + `.parts/`:
- `super.img` → `super.parts/`
- `super.raw.img` → `super.raw.parts/`

Use `-o dir/` to override.

## Troubleshooting

| Error | Cause & Solution |
|-------|------------------|
| `invalid LP header magic: 0x00000000` | Metadata offset mismatch. Update to v1.0.1+ which fixes this. |
| `no valid geometry found` | File is not a valid super image, or is in an unsupported format. |
| `sparse: raw-size mismatch` | Corrupted sparse image. Try `simg2img` first to validate. |
| `permission denied` | Make sure output directory is writable. |


## Credits

- **[soe1hom-arch](https://github.com/soe1hom-arch)** — Go implementation and maintenance
- This project Combines functionality inspired by AOSP-derived tools: `simg2img`, `img2simg`, `lpunpack`, and `lpmake`.
  - `simg2img` — sparse to raw conversion (AOSP sparse format)
  - `lpunpack` — LP metadata parsing & partition extraction (AOSP liblp)
- [AOSP liblp](https://android.googlesource.com/platform/system/core/+/refs/heads/main/fs_mgr/liblp/) — Logical partition metadata format
- [AOSP sparse format](https://android.googlesource.com/platform/system/core/+/refs/heads/main/libsparse/sparse_format.h) — Sparse image format

## Related

- [simg2img](https://github.com/soe1hom-arch/simg2img) — sparse to raw converter (standalone)
- [lpunpack](https://github.com/soe1hom-arch/lpunpack) — LP partition extractor (standalone)

## Limitations
* Targets liblp v10.0–v10.2 linear and zero extents; Virtual A/B cow snapshots and encrypted metadata are not handled. 
* ​--to-raw - spools stdin to a temporary file so io.ReaderAt random access remains bounded in memory

## License

[Apache License 2.0](https://github.com/soe1hom-arch/Simpack/blob/main/LICENSE?) 
