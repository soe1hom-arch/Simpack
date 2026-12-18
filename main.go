// Copyright 2026 soe1hom-arch
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const version = "2.1.0"

type stringSlice []string

func (s *stringSlice) String() string { return strings.Join(*s, ",") }
func (s *stringSlice) Set(v string) error {
	for _, item := range strings.Split(v, ",") {
		if t := strings.TrimSpace(item); t != "" {
			*s = append(*s, t)
		}
	}
	return nil
}

func main() {
	var (
		verbose      bool
		listOnly     bool
		dumpJSON     bool
		outDir       string
		showVer      bool
		toRaw        bool
		toSparse     bool
		packMode     bool
		packSparse   bool
		verifyCRC    bool
		slotMode     string
		blockSize    uint
		deviceSize   uint64
		metadataSize uint
		slotCount    uint
		groupName    string
		parts        stringSlice
		extraDevs    stringSlice
	)

	flag.BoolVar(&verbose, "v", false, "Verbose output")
	flag.BoolVar(&verbose, "verbose", false, "Verbose output")
	flag.BoolVar(&listOnly, "l", false, "List partitions only")
	flag.BoolVar(&listOnly, "list", false, "List partitions only")
	flag.BoolVar(&dumpJSON, "dump", false, "Dump LP metadata as JSON")
	flag.StringVar(&outDir, "o", "", "Output directory or output file")
	flag.StringVar(&outDir, "output", "", "Output directory or output file")
	flag.BoolVar(&showVer, "version", false, "Show version")
	flag.BoolVar(&toRaw, "to-raw", false, "Convert sparse image to raw (simg2img)")
	flag.BoolVar(&toRaw, "raw", false, "Alias for --to-raw")
	flag.BoolVar(&toSparse, "to-sparse", false, "Convert raw image to sparse (img2simg)")
	flag.BoolVar(&packMode, "pack", false, "Pack a directory of .img files into super.img (lpmake)")
	flag.BoolVar(&packSparse, "pack-sparse", false, "Output sparse super.img when using --pack")
	flag.BoolVar(&verifyCRC, "verify-crc", false, "Verify sparse CRC32 chunks")
	flag.StringVar(&slotMode, "slot", "0", "LP slot to inspect/extract: 0, 1, or all")
	flag.UintVar(&blockSize, "block-size", 4096, "Sparse block size for --to-sparse / --pack-sparse")
	flag.Uint64Var(&deviceSize, "device-size", 0, "Super device size in bytes for --pack (0 = auto)")
	flag.UintVar(&metadataSize, "metadata-size", 65536, "LP metadata slot size in bytes for --pack")
	flag.UintVar(&slotCount, "slots", 2, "LP metadata slot count for --pack")
	flag.StringVar(&groupName, "group", "main", "LP partition group name for --pack")
	flag.Var(&parts, "p", "Extract/list specific partition(s), comma-separated or repeatable")
	flag.Var(&parts, "partition", "Extract/list specific partition(s)")
	flag.Var(&extraDevs, "device", "Additional super block device image(s)")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, `simpack v%s — Full replacement for simg2img, img2simg, lpunpack, and lpmake.

Usage:
  simpack [options] <super.img> [extra_super_parts...]
  simpack --to-raw [options] <sparse.img|-> [output_raw|-]
  simpack --to-sparse [options] <raw.img> [output_sparse|-]
  simpack --pack [options] <parts_dir> [output_super.img]

Examples:
  simpack super.img
  simpack --slot all -v -o parts/ super.img
  simpack -l --slot 1 super.img
  simpack --dump super.img > lp.json
  simpack -p system_a,vendor_a super.img
  simpack --to-raw --verify-crc system.img system.raw.img
  simpack --to-sparse system.raw.img system.sparse.img
  simpack --pack --pack-sparse -o super_new.img super.parts/
`, version)
	}

	flag.Parse()

	if showVer {
		fmt.Printf("simpack v%s\n", version)
		return
	}
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(1)
	}

	input := flag.Arg(0)

	if packMode {
		outPath := outDir
		if outPath == "" && flag.NArg() >= 2 {
			outPath = flag.Arg(1)
		}
		if outPath == "" {
			outPath = "super_packed.img"
		}
		err := PackSuperImage(PackOptions{
			InputDir:     input,
			OutputPath:   outPath,
			DeviceSize:   deviceSize,
			MetadataSz:   uint32(metadataSize),
			SlotCount:    uint32(slotCount),
			GroupName:    groupName,
			OutputSparse: packSparse,
			BlockSize:    uint32(blockSize),
			Verbose:      verbose,
		})
		if err != nil {
			fmt.Fprintf(os.Stderr, "Error: pack failed: %v\n", err)
			os.Exit(1)
		}
		if !verbose {
			fmt.Printf("Packed super image to %s\n", outPath)
		}
		return
	}

	if toSparse {
		outPath := outDir
		if outPath == "" && flag.NArg() >= 2 {
			outPath = flag.Arg(1)
		}
		if outPath == "" {
			outPath = input + ".sparse"
		}
		if err := rawToSparseFile(input, outPath, uint32(blockSize), verbose); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if toRaw {
		outPath := outDir
		if outPath == "" && flag.NArg() >= 2 {
			outPath = flag.Arg(1)
		}
		if outPath == "" {
			outPath = input + ".raw"
		}
		if err := sparseToRawFile(input, outPath, verifyCRC, verbose); err != nil {
			fmt.Fprintf(os.Stderr, "Error: %v\n", err)
			os.Exit(1)
		}
		return
	}

	// Super image mode (lpunpack replacement)
	var devPaths []string
	devPaths = append(devPaths, input)
	if flag.NArg() > 1 {
		devPaths = append(devPaths, flag.Args()[1:]...)
	}
	devPaths = append(devPaths, extraDevs...)

	var readers []io.ReaderAt
	var closers []io.Closer
	var primarySize int64

	for i, p := range devPaths {
		f, err := os.Open(p)
		if err != nil {
			closeAll(closers)
			fmt.Fprintf(os.Stderr, "Error: open %s: %v\n", p, err)
			os.Exit(1)
		}
		isSparse, err := IsSparseImage(f)
		if err != nil {
			f.Close()
			closeAll(closers)
			fmt.Fprintf(os.Stderr, "Error: read %s: %v\n", p, err)
			os.Exit(1)
		}
		if isSparse {
			sr, err := NewSparseReaderAt(f, verifyCRC && i == 0)
			if err != nil {
				f.Close()
				closeAll(closers)
				fmt.Fprintf(os.Stderr, "Error: sparse %s: %v\n", p, err)
				os.Exit(1)
			}
			if sr.crcMismatch {
				fmt.Fprintf(os.Stderr, "Warning: CRC32 mismatch in %s: %s\n", p, strings.Join(sr.crcDetails, "; "))
			}
			readers = append(readers, sr)
			closers = append(closers, sr)
			if i == 0 {
				primarySize = sr.Size()
			}
		} else {
			fi, err := f.Stat()
			if err != nil {
				f.Close()
				closeAll(closers)
				fmt.Fprintf(os.Stderr, "Error: stat %s: %v\n", p, err)
				os.Exit(1)
			}
			readers = append(readers, f)
			closers = append(closers, f)
			if i == 0 {
				primarySize = fi.Size()
			}
		}
	}
	defer closeAll(closers)

	super, err := OpenSuperImageMulti(readers, primarySize, slotMode, verbose)
	if err != nil {
		fmt.Fprintf(os.Stderr, "Error: LP parse failed: %v\n", err)
		os.Exit(1)
	}

	if dumpJSON {
		if err := super.DumpJSON(os.Stdout); err != nil {
			fmt.Fprintf(os.Stderr, "Error: dump failed: %v\n", err)
			os.Exit(1)
		}
		return
	}
	if listOnly {
		super.ListPartitions(parts)
		return
	}
	if outDir == "" {
		outDir = stripExt(input) + ".parts"
	}
	if err := super.ExtractPartitions(outDir, parts); err != nil {
		fmt.Fprintf(os.Stderr, "Error: extraction failed: %v\n", err)
		os.Exit(1)
	}
	if !verbose {
		fmt.Printf("Extracted partition(s) to %s/\n", outDir)
	}
}

func closeAll(closers []io.Closer) {
	for i := len(closers) - 1; i >= 0; i-- {
		_ = closers[i].Close()
	}
}

func stripExt(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '.' {
			return path[:i]
		}
		if path[i] == os.PathSeparator {
			break
		}
	}
	return path
}

func sparseToRawFile(input, output string, verifyCRC, verbose bool) error {
	var dst io.Writer
	if output == "-" {
		dst = os.Stdout
	} else {
		f, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return err
		}
		defer f.Close()
		dst = f
	}

	if input == "-" {
		tmp, err := os.CreateTemp("", "simpack-stdin-*.img")
		if err != nil {
			return err
		}
		tmpName := tmp.Name()
		defer os.Remove(tmpName)
		defer tmp.Close()
		if _, err := io.Copy(tmp, os.Stdin); err != nil {
			return err
		}
		input = tmpName
	}

	f, err := os.Open(input)
	if err != nil {
		return err
	}
	isSparse, err := IsSparseImage(f)
	if err != nil {
		f.Close()
		return err
	}
	if !isSparse {
		defer f.Close()
		_, err = io.Copy(dst, f)
		return err
	}
	sr, err := NewSparseReaderAt(f, verifyCRC)
	if err != nil {
		f.Close()
		return err
	}
	defer sr.Close()
	if sr.crcMismatch {
		fmt.Fprintf(os.Stderr, "Warning: CRC32 mismatch: %s\n", strings.Join(sr.crcDetails, "; "))
	}
	if verbose {
		fmt.Fprintf(os.Stderr, "Converting sparse (%s) -> raw\n", formatSize(sr.Size()))
	}
	_, err = io.Copy(dst, io.NewSectionReader(sr, 0, sr.Size()))
	return err
}

func rawToSparseFile(input, output string, blockSize uint32, verbose bool) error {
	f, err := os.Open(input)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return err
	}

	var dst io.Writer
	if output == "-" {
		dst = os.Stdout
	} else {
		out, err := os.OpenFile(output, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
		if err != nil {
			return err
		}
		defer out.Close()
		dst = out
	}
	if verbose {
		fmt.Fprintf(os.Stderr, "Converting raw (%s) -> sparse (block %d)\n", formatSize(fi.Size()), blockSize)
	}
	return RawToSparse(f, fi.Size(), dst, blockSize)
}
