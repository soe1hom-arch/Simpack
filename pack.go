// Copyright 2026 soe1hom-arch
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	lpPackDefaultMetaSize   uint32 = 65536
	lpPackDefaultSlotCount  uint32 = 2
	lpPackDefaultBlockSize  uint32 = 4096
	lpPackHeaderSizeV10_0          = 128
	lpPackAlignmentBytes           = 1024 * 1024 // 1 MiB align for partitions
	lpPackAlignmentSectors         = lpPackAlignmentBytes / LPSectorSize
	lpPackDefaultGroupName         = "main"
	lpPackBlockDevName             = "super"
	lpPackPartEntrySize            = 52 // LpMetadataPartition in liblp v10
	lpPackExtentEntrySize          = 24
	lpPackGroupEntrySize           = 48
	lpPackBlockDevEntrySize        = 64
)

type packInputPart struct {
	name string
	path string
	size uint64
}

type PackOptions struct {
	InputDir    string
	OutputPath  string
	DeviceSize  uint64
	MetadataSz  uint32
	SlotCount   uint32
	GroupName   string
	OutputSparse bool
	BlockSize   uint32
	Verbose     bool
}

func PackSuperImage(opts PackOptions) error {
	if opts.MetadataSz == 0 {
		opts.MetadataSz = lpPackDefaultMetaSize
	}
	if opts.SlotCount == 0 {
		opts.SlotCount = lpPackDefaultSlotCount
	}
	if opts.GroupName == "" {
		opts.GroupName = lpPackDefaultGroupName
	}
	if opts.BlockSize == 0 {
		opts.BlockSize = lpPackDefaultBlockSize
	}

	entries, err := os.ReadDir(opts.InputDir)
	if err != nil {
		return fmt.Errorf("read input dir %s: %w", opts.InputDir, err)
	}

	var parts []packInputPart
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".img") {
			continue
		}
		fullPath := filepath.Join(opts.InputDir, e.Name())
		fi, err := os.Stat(fullPath)
		if err != nil {
			return err
		}
		if fi.Size() == 0 {
			continue
		}
		name := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
		parts = append(parts, packInputPart{
			name: name,
			path: fullPath,
			size: uint64(fi.Size()),
		})
	}
	if len(parts) == 0 {
		return fmt.Errorf("no .img files found in %s", opts.InputDir)
	}
	sort.Slice(parts, func(i, j int) bool { return parts[i].name < parts[j].name })

	// Layout:
	// [0 .. 4095]                     reserved
	// [4096 .. 8191]                  primary geometry
	// [8192 .. 12287]                 backup geometry
	// [12288 .. 12288+slots*metaSz-1] primary metadata slots
	// [.. +slots*metaSz-1]            backup metadata slots
	// [aligned to 1 MiB]              partition payloads
	metaStart := uint64(LPPartitionReservedBytes + LPMetadataGeometrySize*2)
	metaTotal := uint64(opts.MetadataSz) * uint64(opts.SlotCount) * 2
	firstLogicalSector := alignUp(metaStart+metaTotal, lpPackAlignmentBytes) / LPSectorSize

	curSector := firstLogicalSector
	type partExtent struct {
		startSector uint64
		numSectors  uint64
	}
	layout := make([]partExtent, len(parts))
	for i, p := range parts {
		sectors := (p.size + LPSectorSize - 1) / LPSectorSize
		layout[i] = partExtent{startSector: curSector, numSectors: sectors}
		nextByte := alignUp((curSector+sectors)*LPSectorSize, lpPackAlignmentBytes)
		curSector = nextByte / LPSectorSize
	}

	minDeviceSize := curSector * LPSectorSize
	if opts.DeviceSize == 0 {
		opts.DeviceSize = minDeviceSize
	} else if opts.DeviceSize < minDeviceSize {
		return fmt.Errorf("device size %d is smaller than required %d", opts.DeviceSize, minDeviceSize)
	}

	geomBuf := buildGeometry(opts.MetadataSz, opts.SlotCount, opts.BlockSize)
	metaBuf, err := buildMetadata(parts, layout, opts.GroupName, opts.DeviceSize, firstLogicalSector)
	if err != nil {
		return err
	}
	if uint32(len(metaBuf)) > opts.MetadataSz {
		return fmt.Errorf("metadata (%d bytes) exceeds metadata-size (%d)", len(metaBuf), opts.MetadataSz)
	}
	paddedMeta := make([]byte, opts.MetadataSz)
	copy(paddedMeta, metaBuf)

	targetPath := opts.OutputPath
	var tmpRaw string
	if opts.OutputSparse {
		tmpFile, err := os.CreateTemp("", "simpack-pack-raw-*.img")
		if err != nil {
			return err
		}
		tmpRaw = tmpFile.Name()
		tmpFile.Close()
		defer os.Remove(tmpRaw)
		targetPath = tmpRaw
	}

	out, err := os.OpenFile(targetPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	if err := out.Truncate(int64(opts.DeviceSize)); err != nil {
		out.Close()
		return err
	}

	// Write primary & backup geometry
	if _, err := out.WriteAt(geomBuf, LPPartitionReservedBytes); err != nil {
		out.Close()
		return err
	}
	if _, err := out.WriteAt(geomBuf, LPPartitionReservedBytes+LPMetadataGeometrySize); err != nil {
		out.Close()
		return err
	}

	// Write primary & backup metadata for all slots
	for slot := uint32(0); slot < opts.SlotCount; slot++ {
		pOff := int64(metaStart) + int64(slot)*int64(opts.MetadataSz)
		bOff := int64(metaStart) + int64(opts.SlotCount)*int64(opts.MetadataSz) + int64(slot)*int64(opts.MetadataSz)
		if _, err := out.WriteAt(paddedMeta, pOff); err != nil {
			out.Close()
			return err
		}
		if _, err := out.WriteAt(paddedMeta, bOff); err != nil {
			out.Close()
			return err
		}
	}

	// Write partition payloads
	for i, p := range parts {
		if opts.Verbose {
			fmt.Fprintf(os.Stderr, "Packing %s (%s) @ sector %d...\n", p.name, formatSize(int64(p.size)), layout[i].startSector)
		}
		in, err := os.Open(p.path)
		if err != nil {
			out.Close()
			return err
		}
		dstOff := int64(layout[i].startSector * LPSectorSize)
		if _, err := out.Seek(dstOff, io.SeekStart); err != nil {
			in.Close()
			out.Close()
			return err
		}
		_, err = io.Copy(out, in)
		in.Close()
		if err != nil {
			out.Close()
			return err
		}
	}

	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}

	if opts.OutputSparse {
		if opts.Verbose {
			fmt.Fprintf(os.Stderr, "Converting packed super (%s) -> sparse...\n", formatSize(int64(opts.DeviceSize)))
		}
		return rawToSparseFile(tmpRaw, opts.OutputPath, opts.BlockSize, opts.Verbose)
	}
	return nil
}

func buildGeometry(metaMaxSize, slotCount, logicalBlockSize uint32) []byte {
	buf := make([]byte, 52)
	binary.LittleEndian.PutUint32(buf[0:4], LPMetadataGeometryMagic)
	binary.LittleEndian.PutUint32(buf[4:8], 52)
	binary.LittleEndian.PutUint32(buf[40:44], metaMaxSize)
	binary.LittleEndian.PutUint32(buf[44:48], slotCount)
	binary.LittleEndian.PutUint32(buf[48:52], logicalBlockSize)
	sum := sha256.Sum256(buf)
	copy(buf[8:40], sum[:])
	return buf
}

func buildMetadata(parts []packInputPart, layout []struct {
	startSector uint64
	numSectors  uint64
}, groupName string, deviceSize, firstLogicalSector uint64) ([]byte, error) {
	partOff := uint32(0)
	partBytes := make([]byte, len(parts)*lpPackPartEntrySize)

	extOff := uint32(len(partBytes))
	extBytes := make([]byte, len(parts)*lpPackExtentEntrySize)

	grpOff := extOff + uint32(len(extBytes))
	grpBytes := make([]byte, 2*lpPackGroupEntrySize) // default + main group

	blkOff := grpOff + uint32(len(grpBytes))
	blkBytes := make([]byte, lpPackBlockDevEntrySize)

	// Group 0: "default"
	copy(grpBytes[0:36], "default")
	// Group 1: groupName
	copy(grpBytes[lpPackGroupEntrySize:lpPackGroupEntrySize+36], groupName)
	binary.LittleEndian.PutUint64(grpBytes[lpPackGroupEntrySize+40:lpPackGroupEntrySize+48], deviceSize)

	// Block device 0: "super"
	binary.LittleEndian.PutUint64(blkBytes[0:8], firstLogicalSector)
	binary.LittleEndian.PutUint32(blkBytes[8:12], lpPackAlignmentBytes)
	binary.LittleEndian.PutUint32(blkBytes[12:16], 0)
	binary.LittleEndian.PutUint64(blkBytes[16:24], deviceSize)
	copy(blkBytes[24:60], lpPackBlockDevName)
	binary.LittleEndian.PutUint32(blkBytes[60:64], 0)

	for i, p := range parts {
		po := i * lpPackPartEntrySize
		copy(partBytes[po:po+36], p.name)
		binary.LittleEndian.PutUint32(partBytes[po+36:po+40], 0) // attributes
		binary.LittleEndian.PutUint32(partBytes[po+40:po+44], uint32(i))
		binary.LittleEndian.PutUint32(partBytes[po+44:po+48], 1)
		binary.LittleEndian.PutUint32(partBytes[po+48:po+52], 1) // group_index = 1

		eo := i * lpPackExtentEntrySize
		binary.LittleEndian.PutUint64(extBytes[eo:eo+8], layout[i].numSectors)
		binary.LittleEndian.PutUint32(extBytes[eo+8:eo+12], LPTargetTypeLinear)
		binary.LittleEndian.PutUint64(extBytes[eo+12:eo+20], layout[i].startSector)
		binary.LittleEndian.PutUint32(extBytes[eo+20:eo+24], 0) // target_source = 0
	}

	var tables []byte
	tables = append(tables, partBytes...)
	tables = append(tables, extBytes...)
	tables = append(tables, grpBytes...)
	tables = append(tables, blkBytes...)

	hdr := make([]byte, lpPackHeaderSizeV10_0)
	binary.LittleEndian.PutUint32(hdr[0:4], LPMetadataHeaderMagic)
	binary.LittleEndian.PutUint16(hdr[4:6], LPMetadataMajorVersion)
	binary.LittleEndian.PutUint16(hdr[6:8], 0)
	binary.LittleEndian.PutUint32(hdr[8:12], lpPackHeaderSizeV10_0)
	binary.LittleEndian.PutUint32(hdr[44:48], uint32(len(tables)))
	tblSum := sha256.Sum256(tables)
	copy(hdr[48:80], tblSum[:])

	// Partitions descriptor
	binary.LittleEndian.PutUint32(hdr[80:84], partOff)
	binary.LittleEndian.PutUint32(hdr[84:88], uint32(len(parts)))
	binary.LittleEndian.PutUint32(hdr[88:92], lpPackPartEntrySize)
	// Extents descriptor
	binary.LittleEndian.PutUint32(hdr[92:96], extOff)
	binary.LittleEndian.PutUint32(hdr[96:100], uint32(len(parts)))
	binary.LittleEndian.PutUint32(hdr[100:104], lpPackExtentEntrySize)
	// Groups descriptor
	binary.LittleEndian.PutUint32(hdr[104:108], grpOff)
	binary.LittleEndian.PutUint32(hdr[108:112], 2)
	binary.LittleEndian.PutUint32(hdr[112:116], lpPackGroupEntrySize)
	// BlockDevices descriptor
	binary.LittleEndian.PutUint32(hdr[116:120], blkOff)
	binary.LittleEndian.PutUint32(hdr[120:124], 1)
	binary.LittleEndian.PutUint32(hdr[124:128], lpPackBlockDevEntrySize)

	hdrSum := sha256.Sum256(hdr)
	copy(hdr[12:44], hdrSum[:])

	return append(hdr, tables...), nil
}

func alignUp(v, align uint64) uint64 {
	if align == 0 {
		return v
	}
	rem := v % align
	if rem == 0 {
		return v
	}
	return v + (align - rem)
}
