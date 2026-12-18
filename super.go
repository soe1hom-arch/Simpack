// Copyright 2026 soe1hom-arch
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
)

const (
	LPMetadataGeometryMagic uint32 = 0x616c4467
	LPMetadataHeaderMagic   uint32 = 0x414C5030
	LPMetadataMajorVersion         = 10
	LPMetadataMinorVersionMin      = 0
	LPMetadataMinorVersionMax      = 2
	LPMetadataGeometrySize         = 4096
	LPSectorSize                   = 512
	LPPartitionReservedBytes       = 4096
	LPTargetTypeLinear             = 0
	LPTargetTypeZero               = 1
	LPPartitionAttrSlotSuffixed    = 1 << 1

	scanChunkSize  = 4 * 1024 * 1024
	scanLimitBytes = 256 * 1024 * 1024
)

type LpMetadataGeometry struct {
	Magic             uint32
	StructSize        uint32
	Checksum          [32]byte
	MetadataMaxSize   uint32
	MetadataSlotCount uint32
	LogicalBlockSize  uint32
}

type LpMetadataTableDescriptor struct {
	Offset      uint32
	NumElements uint32
	ElementSize uint32
}

type LpMetadataHeader struct {
	Magic          uint32
	MajorVersion   uint16
	MinorVersion   uint16
	HeaderSize     uint32
	HeaderChecksum [32]byte
	TablesSize     uint32
	TablesChecksum [32]byte
	Partitions     LpMetadataTableDescriptor
	Extents        LpMetadataTableDescriptor
	Groups         LpMetadataTableDescriptor
	BlockDevices   LpMetadataTableDescriptor
	Flags          uint32
}

type LpMetadataExtent struct {
	NumSectors   uint64
	TargetType   uint32
	TargetData   uint64
	TargetSource uint32
}

type LpMetadataPartition struct {
	Name             [36]byte
	Attributes       uint32
	FirstExtentIndex uint32
	NumExtents       uint32
}

type PartitionInfo struct {
	Slot        uint32
	Name        string
	RawName     string
	SlotSuffxed bool
	Size        uint64
	Extents     []LpMetadataExtent
}

type MetadataDump struct {
	GeometryOffset    int64           `json:"geometry_offset"`
	MetadataMaxSize   uint32          `json:"metadata_max_size"`
	MetadataSlotCount uint32          `json:"metadata_slot_count"`
	LogicalBlockSize  uint32          `json:"logical_block_size"`
	Slots             []SlotDump      `json:"slots"`
}

type SlotDump struct {
	Slot         uint32          `json:"slot"`
	Source       string          `json:"source"`
	MajorVersion uint16          `json:"major_version"`
	MinorVersion uint16          `json:"minor_version"`
	Partitions   []PartitionInfo `json:"partitions"`
}

type SuperImage struct {
	devices    []io.ReaderAt
	fileSize   int64
	Geometry   *LpMetadataGeometry
	GeoOffset  int64
	Partitions []PartitionInfo
	Slots      []SlotDump
	verbose    bool
}

func OpenSuperImage(reader io.ReaderAt, fileSize int64, slotMode string, verbose bool) (*SuperImage, error) {
	return OpenSuperImageMulti([]io.ReaderAt{reader}, fileSize, slotMode, verbose)
}

func OpenSuperImageMulti(devices []io.ReaderAt, fileSize int64, slotMode string, verbose bool) (*SuperImage, error) {
	sp := &SuperImage{
		devices:  devices,
		fileSize: fileSize,
		verbose:  verbose,
	}
	if err := sp.parse(slotMode); err != nil {
		return nil, err
	}
	return sp, nil
}

func (sp *SuperImage) primaryReader() io.ReaderAt { return sp.devices[0] }

func parseGeometry(buf []byte) (*LpMetadataGeometry, error) {
	if len(buf) < 52 {
		return nil, fmt.Errorf("geometry buffer too small: %d", len(buf))
	}
	g := &LpMetadataGeometry{
		Magic:      binary.LittleEndian.Uint32(buf[0:4]),
		StructSize: binary.LittleEndian.Uint32(buf[4:8]),
	}
	copy(g.Checksum[:], buf[8:40])
	g.MetadataMaxSize = binary.LittleEndian.Uint32(buf[40:44])
	g.MetadataSlotCount = binary.LittleEndian.Uint32(buf[44:48])
	g.LogicalBlockSize = binary.LittleEndian.Uint32(buf[48:52])

	if g.Magic != LPMetadataGeometryMagic {
		return nil, fmt.Errorf("invalid LP geometry magic: 0x%08X", g.Magic)
	}
	if g.StructSize != 52 {
		return nil, fmt.Errorf("unexpected LP geometry struct size: %d", g.StructSize)
	}
	tmp := make([]byte, 52)
	copy(tmp, buf[:52])
	for i := 8; i < 40; i++ {
		tmp[i] = 0
	}
	if sha256.Sum256(tmp) != g.Checksum {
		return nil, fmt.Errorf("LP geometry checksum mismatch")
	}
	if g.MetadataSlotCount == 0 || g.MetadataMaxSize == 0 || g.MetadataMaxSize%LPSectorSize != 0 {
		return nil, fmt.Errorf("invalid LP geometry slots/maxSize")
	}
	return g, nil
}

func (sp *SuperImage) readGeometryAt(offset int64) (*LpMetadataGeometry, error) {
	buf := make([]byte, 52)
	if _, err := sp.primaryReader().ReadAt(buf, offset); err != nil {
		return nil, err
	}
	return parseGeometry(buf)
}

var geomMagicPattern = []byte{0x67, 0x44, 0x6c, 0x61}

func indexBytes(data, pattern []byte) int {
	if len(data) < len(pattern) {
		return -1
	}
	for i := 0; i <= len(data)-len(pattern); i++ {
		match := true
		for j := 0; j < len(pattern); j++ {
			if data[i+j] != pattern[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func (sp *SuperImage) scanRegion(start, length int64) (*LpMetadataGeometry, int64, error) {
	end := start + length
	if end > sp.fileSize {
		end = sp.fileSize
	}
	pos := start
	var overlap []byte
	for pos < end {
		chunkSize := int64(scanChunkSize)
		if pos+chunkSize > end {
			chunkSize = end - pos
		}
		if chunkSize < 4 {
			break
		}
		buf := make([]byte, chunkSize)
		n, err := sp.primaryReader().ReadAt(buf, pos)
		if err != nil && err != io.EOF {
			break
		}
		if n < 4 {
			break
		}
		data := buf[:n]
		overlapLen := int64(len(overlap))
		searchData := data
		if overlapLen > 0 {
			searchData = make([]byte, overlapLen+int64(len(data)))
			copy(searchData, overlap)
			copy(searchData[overlapLen:], data)
		}
		idx := 0
		for {
			hit := indexBytes(searchData[idx:], geomMagicPattern)
			if hit < 0 {
				break
			}
			relOff := idx + hit
			absOff := pos - overlapLen + int64(relOff)
			if absOff+52 <= sp.fileSize {
				if g, err := sp.readGeometryAt(absOff); err == nil {
					return g, absOff, nil
				}
			}
			idx = relOff + 1
		}
		if len(data) >= 3 {
			overlap = append(overlap[:0], data[len(data)-3:]...)
		} else {
			overlap = append(overlap[:0], data...)
		}
		pos += int64(len(data))
	}
	return nil, 0, fmt.Errorf("no valid LP geometry found")
}

func (sp *SuperImage) findGeometry() (*LpMetadataGeometry, int64, error) {
	off := int64(LPMetadataGeometrySize)
	if g, err := sp.readGeometryAt(off); err == nil {
		return g, off, nil
	}
	return sp.scanRegion(0, scanLimitBytes)
}

func primaryMetadataOffset(g *LpMetadataGeometry, geoOff int64, slot uint32) int64 {
	if geoOff < LPPartitionReservedBytes {
		return geoOff + int64(LPMetadataGeometrySize) + int64(slot)*int64(g.MetadataMaxSize)
	}
	r := LPPartitionReservedBytes + (LPMetadataGeometrySize * 2)
	return int64(r) + int64(slot)*int64(g.MetadataMaxSize)
}

func backupMetadataOffset(g *LpMetadataGeometry, geoOff int64, slot uint32) int64 {
	if geoOff < LPPartitionReservedBytes {
		start := geoOff + int64(LPMetadataGeometrySize) + int64(g.MetadataMaxSize)*int64(g.MetadataSlotCount)
		return start + int64(slot)*int64(g.MetadataMaxSize)
	}
	start := int64(LPPartitionReservedBytes+(LPMetadataGeometrySize*2)) + int64(g.MetadataMaxSize)*int64(g.MetadataSlotCount)
	return start + int64(slot)*int64(g.MetadataMaxSize)
}

func parseHeader(buf []byte) (*LpMetadataHeader, error) {
	if len(buf) < 64 {
		return nil, fmt.Errorf("metadata buffer too small")
	}
	h := &LpMetadataHeader{
		Magic:        binary.LittleEndian.Uint32(buf[0:4]),
		MajorVersion: binary.LittleEndian.Uint16(buf[4:6]),
		MinorVersion: binary.LittleEndian.Uint16(buf[6:8]),
		HeaderSize:   binary.LittleEndian.Uint32(buf[8:12]),
	}
	copy(h.HeaderChecksum[:], buf[12:44])
	h.TablesSize = binary.LittleEndian.Uint32(buf[44:48])
	copy(h.TablesChecksum[:], buf[48:80])
	h.Partitions = LpMetadataTableDescriptor{binary.LittleEndian.Uint32(buf[80:84]), binary.LittleEndian.Uint32(buf[84:88]), binary.LittleEndian.Uint32(buf[88:92])}
	h.Extents = LpMetadataTableDescriptor{binary.LittleEndian.Uint32(buf[92:96]), binary.LittleEndian.Uint32(buf[96:100]), binary.LittleEndian.Uint32(buf[100:104])}
	h.Groups = LpMetadataTableDescriptor{binary.LittleEndian.Uint32(buf[104:108]), binary.LittleEndian.Uint32(buf[108:112]), binary.LittleEndian.Uint32(buf[112:116])}
	h.BlockDevices = LpMetadataTableDescriptor{binary.LittleEndian.Uint32(buf[116:120]), binary.LittleEndian.Uint32(buf[120:124]), binary.LittleEndian.Uint32(buf[124:128])}
	if h.MinorVersion >= 2 && len(buf) >= 132 {
		h.Flags = binary.LittleEndian.Uint32(buf[128:132])
	}
	if h.Magic != LPMetadataHeaderMagic {
		return nil, fmt.Errorf("invalid LP header magic: 0x%08X", h.Magic)
	}
	if h.MajorVersion != LPMetadataMajorVersion || h.MinorVersion < LPMetadataMinorVersionMin || h.MinorVersion > LPMetadataMinorVersionMax {
		return nil, fmt.Errorf("unsupported LP version %d.%d", h.MajorVersion, h.MinorVersion)
	}
	return h, nil
}

func (sp *SuperImage) readMetadataSlot(g *LpMetadataGeometry, slot uint32, offset int64, source string) (SlotDump, error) {
	buf := make([]byte, g.MetadataMaxSize)
	if _, err := sp.primaryReader().ReadAt(buf, offset); err != nil {
		return SlotDump{}, err
	}
	h, err := parseHeader(buf)
	if err != nil {
		return SlotDump{}, err
	}
	tblOff := int64(h.HeaderSize)
	if tblOff+int64(h.TablesSize) > int64(g.MetadataMaxSize) {
		return SlotDump{}, fmt.Errorf("LP tables exceed metadata_max_size")
	}
	td := buf[tblOff : tblOff+int64(h.TablesSize)]
	if sha256.Sum256(td) != h.TablesChecksum {
		return SlotDump{}, fmt.Errorf("LP tables checksum mismatch")
	}

	extents := make([]LpMetadataExtent, h.Extents.NumElements)
	for i := uint32(0); i < h.Extents.NumElements; i++ {
		eo := int64(h.Extents.Offset) + int64(i)*int64(h.Extents.ElementSize)
		if eo+24 > int64(len(td)) {
			return SlotDump{}, fmt.Errorf("extent %d truncated", i)
		}
		extents[i] = LpMetadataExtent{
			NumSectors:   binary.LittleEndian.Uint64(td[eo : eo+8]),
			TargetType:   binary.LittleEndian.Uint32(td[eo+8 : eo+12]),
			TargetData:   binary.LittleEndian.Uint64(td[eo+12 : eo+20]),
			TargetSource: binary.LittleEndian.Uint32(td[eo+20 : eo+24]),
		}
	}

	var parts []PartitionInfo
	for i := uint32(0); i < h.Partitions.NumElements; i++ {
		po := int64(h.Partitions.Offset) + int64(i)*int64(h.Partitions.ElementSize)
		if po+48 > int64(len(td)) {
			return SlotDump{}, fmt.Errorf("partition %d truncated", i)
		}
		var raw LpMetadataPartition
		copy(raw.Name[:], td[po:po+36])
		raw.Attributes = binary.LittleEndian.Uint32(td[po+36 : po+40])
		raw.FirstExtentIndex = binary.LittleEndian.Uint32(td[po+40 : po+44])
		raw.NumExtents = binary.LittleEndian.Uint32(td[po+44 : po+48])

		rawName := cString(raw.Name[:])
		if rawName == "" || raw.NumExtents == 0 {
			continue
		}
		if int(raw.FirstExtentIndex+raw.NumExtents) > len(extents) {
			return SlotDump{}, fmt.Errorf("partition %s extent range invalid", rawName)
		}

		var pExts []LpMetadataExtent
		var pSize uint64
		for j := raw.FirstExtentIndex; j < raw.FirstExtentIndex+raw.NumExtents; j++ {
			e := extents[j]
			if e.TargetType == LPTargetTypeLinear || e.TargetType == LPTargetTypeZero {
				pExts = append(pExts, e)
				pSize += e.NumSectors * LPSectorSize
			}
		}
		if pSize == 0 {
			continue
		}

		suffixed := (raw.Attributes & LPPartitionAttrSlotSuffixed) != 0
		name := rawName
		if suffixed {
			suffix := "_a"
			if slot == 1 {
				suffix = "_b"
			}
			if !strings.HasSuffix(name, suffix) {
				name += suffix
			}
		}
		parts = append(parts, PartitionInfo{
			Slot:        slot,
			Name:        name,
			RawName:     rawName,
			SlotSuffxed: suffixed,
			Size:        pSize,
			Extents:     pExts,
		})
	}

	return SlotDump{
		Slot:         slot,
		Source:       source,
		MajorVersion: h.MajorVersion,
		MinorVersion: h.MinorVersion,
		Partitions:   parts,
	}, nil
}

func (sp *SuperImage) parse(slotMode string) error {
	g, geoOff, err := sp.findGeometry()
	if err != nil {
		return err
	}
	sp.Geometry = g
	sp.GeoOffset = geoOff

	var slotsToRead []uint32
	switch strings.ToLower(slotMode) {
	case "all":
		for s := uint32(0); s < g.MetadataSlotCount; s++ {
			slotsToRead = append(slotsToRead, s)
		}
	case "1", "b":
		slotsToRead = []uint32{1}
	default:
		slotsToRead = []uint32{0}
	}

	for _, slot := range slotsToRead {
		if slot >= g.MetadataSlotCount {
			continue
		}
		sd, err := sp.readMetadataSlot(g, slot, primaryMetadataOffset(g, geoOff, slot), "primary")
		if err != nil {
			sd, err = sp.readMetadataSlot(g, slot, backupMetadataOffset(g, geoOff, slot), "backup")
			if err != nil {
				if sp.verbose {
					fmt.Fprintf(os.Stderr, "Warning: slot %d unavailable: %v\n", slot, err)
				}
				continue
			}
		}
		sp.Slots = append(sp.Slots, sd)
		sp.Partitions = append(sp.Partitions, sd.Partitions...)
	}

	if len(sp.Partitions) == 0 {
		return fmt.Errorf("no valid partitions found in requested slot(s)")
	}
	return nil
}

func (sp *SuperImage) FilterPartitions(names []string) []PartitionInfo {
	if len(names) == 0 {
		return sp.Partitions
	}
	want := make(map[string]bool, len(names))
	for _, n := range names {
		want[strings.TrimSpace(n)] = true
	}
	var out []PartitionInfo
	for _, p := range sp.Partitions {
		if want[p.Name] || want[p.RawName] {
			out = append(out, p)
		}
	}
	return out
}

func (sp *SuperImage) ExtractPartitions(outDir string, filterNames []string) error {
	parts := sp.FilterPartitions(filterNames)
	if len(parts) == 0 {
		return fmt.Errorf("no matching partitions to extract")
	}
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return err
	}
	for _, part := range parts {
		if sp.verbose {
			fmt.Fprintf(os.Stderr, "Extracting %s (%s)...\n", part.Name, formatSize(int64(part.Size)))
		}
		if err := sp.extractOne(part, outDir); err != nil {
			return fmt.Errorf("%s: %w", part.Name, err)
		}
	}
	return nil
}

func (sp *SuperImage) extractOne(part PartitionInfo, outDir string) error {
	outPath := filepath.Join(outDir, part.Name+".img")
	out, err := os.OpenFile(outPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	defer out.Close()

	if part.Size > 0 {
		_ = out.Truncate(int64(part.Size))
	}

	var written int64
	zeros := make([]byte, 1024*1024)
	for idx, ext := range part.Extents {
		dataSize := int64(ext.NumSectors * LPSectorSize)
		if dataSize == 0 {
			continue
		}
		if _, err := out.Seek(written, io.SeekStart); err != nil {
			return fmt.Errorf("extent %d seek: %w", idx, err)
		}
		switch ext.TargetType {
		case LPTargetTypeLinear:
			devIdx := int(ext.TargetSource)
			if devIdx >= len(sp.devices) {
				devIdx = 0
			}
			physOff := int64(ext.TargetData * LPSectorSize)
			n, err := io.CopyN(out, io.NewSectionReader(sp.devices[devIdx], physOff, dataSize), dataSize)
			if err != nil || n != dataSize {
				return fmt.Errorf("extent %d copy: %w", idx, err)
			}
		case LPTargetTypeZero:
			rem := dataSize
			for rem > 0 {
				n := int64(len(zeros))
				if rem < n {
					n = rem
				}
				nw, err := out.Write(zeros[:n])
				if err != nil {
					return fmt.Errorf("extent %d zero: %w", idx, err)
				}
				rem -= int64(nw)
			}
		}
		written += dataSize
	}
	return out.Sync()
}

func (sp *SuperImage) ListPartitions(filterNames []string) {
	parts := sp.FilterPartitions(filterNames)
	fmt.Println("Partitions in super image:")
	for _, p := range parts {
		fmt.Printf("  [slot %d] %-36s %s\n", p.Slot, p.Name+":", formatSize(int64(p.Size)))
	}
	fmt.Printf("Total: %d partition(s)\n", len(parts))
}

func (sp *SuperImage) DumpJSON(w io.Writer) error {
	dump := MetadataDump{
		GeometryOffset:    sp.GeoOffset,
		MetadataMaxSize:   sp.Geometry.MetadataMaxSize,
		MetadataSlotCount: sp.Geometry.MetadataSlotCount,
		LogicalBlockSize:  sp.Geometry.LogicalBlockSize,
		Slots:             sp.Slots,
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(dump)
}

func cString(buf []byte) string {
	for i, b := range buf {
		if b == 0 {
			return strings.TrimRight(string(buf[:i]), "\x00")
		}
	}
	return strings.TrimRight(string(buf), "\x00")
}

func formatSize(b int64) string {
	const unit = 1024
	if b < unit {
		return fmt.Sprintf("%d B", b)
	}
	div, exp := int64(unit), 0
	for n := b / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(b)/float64(div), "KMGTPE"[exp])
}
