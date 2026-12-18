#!/usr/bin/env bash
set -e

APP="simpack"
OUT="dist"
rm -rf "$OUT"
mkdir -p "$OUT"

TARGETS=(
  "linux/amd64"
  "linux/arm64"
  "linux/386"
  "android/arm64"
  "windows/amd64"
  "windows/arm64"
  "darwin/amd64"
  "darwin/arm64"
)

for target in "${TARGETS[@]}"; do
  GOOS="${target%/*}"
  GOARCH="${target#*/}"
  EXT=""
  [ "$GOOS" = "windows" ] && EXT=".exe"

  OUTPUT="${OUT}/${APP}-${GOOS}-${GOARCH}${EXT}"
  echo "Building $OUTPUT..."
  CGO_ENABLED=0 GOOS="$GOOS" GOARCH="$GOARCH" \
    go build -trimpath -ldflags="-s -w" -o "$OUTPUT" .
done

echo "Selesai! Semua binary ada di folder $OUT/"
