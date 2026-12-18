package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestRawToSparseAndBack(t *testing.T) {
	dir := t.TempDir()
	rawPath := filepath.Join(dir, "sample.raw")

	raw := make([]byte, 4096*4)
	copy(raw[0:4], []byte{0xAA, 0xBB, 0xCC, 0xDD})
	copy(raw[4096:4100], []byte{0xAA, 0xBB, 0xCC, 0xDD})
	for i := 4096; i < 8192; i += 4 {
		copy(raw[i:i+4], []byte{0xAA, 0xBB, 0xCC, 0xDD})
	}
	raw[8192] = 0x42
	if err := os.WriteFile(rawPath, raw, 0644); err != nil {
		t.Fatal(err)
	}

	sparsePath := filepath.Join(dir, "sample.sparse")
	if err := rawToSparseFile(rawPath, sparsePath, 4096, false); err != nil {
		t.Fatal(err)
	}

	outRaw := filepath.Join(dir, "out.raw")
	if err := sparseToRawFile(sparsePath, outRaw, true, false); err != nil {
		t.Fatal(err)
	}

	got, err := os.ReadFile(outRaw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("round-trip mismatch: got %d bytes, want %d", len(got), len(raw))
	}
}
