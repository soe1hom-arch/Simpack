// Copyright 2026 soe1hom-arch
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"sort"
)

const (
	SparseHeaderMagic uint32 = 0xED26FF3A
	SparseHeaderSize         = 28
	ChunkHeaderSize          = 12

	ChunkTypeRaw      uint16 = 0xCAC1
	ChunkTypeFill     uint16 = 0xCAC2
	ChunkTypeDontCare uint16 = 0xCAC3
	ChunkTypeCRC32    uint16 = 0xCAC4
)

type SparseHeader struct {
	Magic         uint32
	MajorVersion  uint16
	MinorVersion  uint16
	FileHeaderSz  uint16
	ChunkHeaderSz uint16
	BlockSz       uint32
	TotalBlocks   uint32
	TotalChunks   uint32
	ImageChecksum uint32
}

type ChunkHeader struct {
	ChunkType uint16
	Reserved  uint16
	ChunkSz   uint32
	TotalSz   uint32
}

type chunkEntry struct {
	rawOffset int64
	rawSize   int64
	chunkType uint16
	fileOff   int64
	fillBytes [4]byte
}

type SparseReaderAt struct {
	file         *os.File
	header       SparseHeader
	chunks       []chunkEntry
	totalSize    int64
	crcVerified  bool
	crcMismatch  bool
	crcDetails   []string
	ownsFile     bool
}

func IsSparseReaderAt(r io.ReaderAt) (bool, error) {
	var magic [4]byte
	if _, err := r.ReadAt(magic[:], 0); err != nil {
		return false, err
	}
	return binary.LittleEndian.Uint32(magic[:]) == SparseHeaderMagic, nil
}

func IsSparseImage(f *os.File) (bool, error) {
	return IsSparseReaderAt(f)
}

func ReadSparseHeader(r io.Reader) (SparseHeader, error) {
	buf := make([]byte, SparseHeaderSize)
	if _, err := io.ReadFull(r, buf); err != nil {
		return SparseHeader{}, fmt.Errorf("reading sparse header: %w", err)
	}

	h := SparseHeader{
		Magic:         binary.LittleEndian.Uint32(buf[0:4]),
		MajorVersion:  binary.LittleEndian.Uint16(buf[4:6]),
		MinorVersion:  binary.LittleEndian.Uint16(buf[6:8]),
		FileHeaderSz:  binary.LittleEndian.Uint16(buf[8:10]),
		ChunkHeaderSz: binary.LittleEndian.Uint16(buf[10:12]),
		BlockSz:       binary.LittleEndian.Uint32(buf[12:16]),
		TotalBlocks:   binary.LittleEndian.Uint32(buf[16:20]),
		TotalChunks:   binary.LittleEndian.Uint32(buf[20:24]),
		ImageChecksum: binary.LittleEndian.Uint32(buf[24:28]),
	}

	if h.Magic != SparseHeaderMagic {
		return SparseHeader{}, fmt.Errorf("invalid sparse header magic: 0x%08X (expected 0x%08X)", h.Magic, SparseHeaderMagic)
	}
	if h.MajorVersion != 1 {
		return SparseHeader{}, fmt.Errorf("unsupported sparse major version: %d (expected 1)", h.MajorVersion)
	}
	if h.BlockSz == 0 || h.BlockSz%4 != 0 {
		return SparseHeader{}, fmt.Errorf("invalid sparse block size: %d", h.BlockSz)
	}
	if int64(h.FileHeaderSz) < SparseHeaderSize {
		return SparseHeader{}, fmt.Errorf("sparse file header too small: %d", h.FileHeaderSz)
	}
	return h, nil
}

func ReadChunkHeader(r io.Reader) (ChunkHeader, error) {
	buf := make([]byte, ChunkHeaderSize)
	if _, err := io.ReadFull(r, buf); err != nil {
		return ChunkHeader{}, fmt.Errorf("reading chunk header: %w", err)
	}
	return ChunkHeader{
		ChunkType: binary.LittleEndian.Uint16(buf[0:2]),
		Reserved:  binary.LittleEndian.Uint16(buf[2:4]),
		ChunkSz:   binary.LittleEndian.Uint32(buf[4:8]),
		TotalSz:   binary.LittleEndian.Uint32(buf[8:12]),
	}, nil
}

func NewSparseReaderAt(file *os.File, verifyCRC bool) (*SparseReaderAt, error) {
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("seek to start: %w", err)
	}
	header, err := ReadSparseHeader(file)
	if err != nil {
		return nil, err
	}
	if extra := int64(header.FileHeaderSz) - SparseHeaderSize; extra > 0 {
		if _, err := file.Seek(extra, io.SeekCurrent); err != nil {
			return nil, fmt.Errorf("skipping extended sparse header: %w", err)
		}
	}

	s := &SparseReaderAt{
		file:      file,
		header:    header,
		chunks:    make([]chunkEntry, 0, header.TotalChunks),
		totalSize: int64(header.TotalBlocks) * int64(header.BlockSz),
		ownsFile:  true,
	}

	blockSz := int64(header.BlockSz)
	var rawOffset int64
	var runningCRC uint32

	for i := uint32(0); i < header.TotalChunks; i++ {
		ch, err := ReadChunkHeader(file)
		if err != nil {
			return nil, fmt.Errorf("chunk %d: %w", i, err)
		}
		chHdrSz := int64(header.ChunkHeaderSz)
		if int64(ch.TotalSz) < chHdrSz {
			return nil, fmt.Errorf("chunk %d: total size %d < chunk header size %d", i, ch.TotalSz, header.ChunkHeaderSz)
		}
		payloadSize := int64(ch.TotalSz) - chHdrSz
		rawSize := int64(ch.ChunkSz) * blockSz

		switch ch.ChunkType {
		case ChunkTypeRaw:
			if payloadSize != rawSize {
				return nil, fmt.Errorf("chunk %d (RAW): payload %d != expected %d", i, payloadSize, rawSize)
			}
			pos, err := file.Seek(0, io.SeekCurrent)
			if err != nil {
				return nil, fmt.Errorf("chunk %d: tell: %w", i, err)
			}
			s.chunks = append(s.chunks, chunkEntry{
				rawOffset: rawOffset,
				rawSize:   rawSize,
				chunkType: ChunkTypeRaw,
				fileOff:   pos,
			})
			if verifyCRC {
				buf := make([]byte, 64*1024)
				rem := payloadSize
				for rem > 0 {
					n := int64(len(buf))
					if rem < n {
						n = rem
					}
					nr, err := io.ReadFull(file, buf[:n])
					if err != nil {
						return nil, fmt.Errorf("chunk %d: crc read raw: %w", i, err)
					}
					runningCRC = crc32.Update(runningCRC, crc32.IEEETable, buf[:nr])
					rem -= int64(nr)
				}
			} else {
				if _, err := file.Seek(payloadSize, io.SeekCurrent); err != nil {
					return nil, fmt.Errorf("chunk %d: seek payload: %w", i, err)
				}
			}

		case ChunkTypeFill:
			if payloadSize != 4 {
				return nil, fmt.Errorf("chunk %d (FILL): payload size %d != 4", i, payloadSize)
			}
			var fill [4]byte
			if _, err := io.ReadFull(file, fill[:]); err != nil {
				return nil, fmt.Errorf("chunk %d: read fill: %w", i, err)
			}
			s.chunks = append(s.chunks, chunkEntry{
				rawOffset: rawOffset,
				rawSize:   rawSize,
				chunkType: ChunkTypeFill,
				fillBytes: fill,
			})
			if verifyCRC {
				pat := make([]byte, 4096)
				for k := 0; k < len(pat); k += 4 {
					copy(pat[k:k+4], fill[:])
				}
				rem := rawSize
				for rem > 0 {
					n := int64(len(pat))
					if rem < n {
						n = rem
					}
					runningCRC = crc32.Update(runningCRC, crc32.IEEETable, pat[:n])
					rem -= n
				}
			}

		case ChunkTypeDontCare:
			if payloadSize > 0 {
				if _, err := file.Seek(payloadSize, io.SeekCurrent); err != nil {
					return nil, fmt.Errorf("chunk %d: seek dontcare: %w", i, err)
				}
			}
			s.chunks = append(s.chunks, chunkEntry{
				rawOffset: rawOffset,
				rawSize:   rawSize,
				chunkType: ChunkTypeDontCare,
			})
			if verifyCRC {
				zeros := make([]byte, 4096)
				rem := rawSize
				for rem > 0 {
					n := int64(len(zeros))
					if rem < n {
						n = rem
					}
					runningCRC = crc32.Update(runningCRC, crc32.IEEETable, zeros[:n])
					rem -= n
				}
			}

		case ChunkTypeCRC32:
			if payloadSize != 4 {
				return nil, fmt.Errorf("chunk %d (CRC32): payload size %d != 4", i, payloadSize)
			}
			var crcBuf [4]byte
			if _, err := io.ReadFull(file, crcBuf[:]); err != nil {
				return nil, fmt.Errorf("chunk %d: read crc32: %w", i, err)
			}
			if verifyCRC {
				expected := binary.LittleEndian.Uint32(crcBuf[:])
				s.crcVerified = true
				if runningCRC != expected {
					s.crcMismatch = true
					s.crcDetails = append(s.crcDetails, fmt.Sprintf("chunk %d: got 0x%08X != expected 0x%08X", i, runningCRC, expected))
				}
			}

		default:
			return nil, fmt.Errorf("chunk %d: unknown type 0x%04X", i, ch.ChunkType)
		}

		rawOffset += rawSize
	}

	if rawOffset != s.totalSize {
		return nil, fmt.Errorf("sparse: raw-size mismatch — chunks sum to %d, header declares %d", rawOffset, s.totalSize)
	}
	return s, nil
}

func (s *SparseReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	if off < 0 {
		return 0, fmt.Errorf("sparse: negative offset %d", off)
	}
	if off >= s.totalSize {
		return 0, io.EOF
	}
	if maxEnd := s.totalSize; off+int64(len(p)) > maxEnd {
		p = p[:int(maxEnd-off)]
	}

	totalN := 0
	for len(p) > 0 {
		idx := s.findChunk(off)
		if idx < 0 {
			return totalN, fmt.Errorf("sparse: no chunk covers raw offset %d", off)
		}
		ch := &s.chunks[idx]
		chunkOff := off - ch.rawOffset
		remaining := ch.rawSize - chunkOff
		toRead := int64(len(p))
		if toRead > remaining {
			toRead = remaining
		}

		var n int
		var err error
		switch ch.chunkType {
		case ChunkTypeRaw:
			n, err = s.file.ReadAt(p[:toRead], ch.fileOff+chunkOff)
		case ChunkTypeFill:
			n, err = readFillAt(p[:toRead], ch.fillBytes, chunkOff)
		case ChunkTypeDontCare:
			clear(p[:toRead])
			n = int(toRead)
		default:
			return totalN, fmt.Errorf("sparse: unexpected chunk type 0x%04X", ch.chunkType)
		}
		totalN += n
		if err != nil {
			return totalN, err
		}
		p = p[n:]
		off += int64(n)
	}
	return totalN, nil
}

func (s *SparseReaderAt) findChunk(off int64) int {
	i := sort.Search(len(s.chunks), func(i int) bool {
		return s.chunks[i].rawOffset > off
	})
	i--
	if i < 0 || off >= s.chunks[i].rawOffset+s.chunks[i].rawSize {
		return -1
	}
	return i
}

func readFillAt(p []byte, fill [4]byte, chunkOff int64) (int, error) {
	start := int(chunkOff % 4)
	for i := range p {
		p[i] = fill[(start+i)%4]
	}
	return len(p), nil
}

func (s *SparseReaderAt) Size() int64 { return s.totalSize }
func (s *SparseReaderAt) Close() error {
	if s.ownsFile && s.file != nil {
		return s.file.Close()
	}
	return nil
}

// RawToSparse converts a raw image to Android sparse format (img2simg equivalent).
func RawToSparse(r io.ReaderAt, size int64, dst io.Writer, blockSize uint32) error {
	if blockSize == 0 || blockSize%4 != 0 {
		blockSize = 4096
	}
	bs := int64(blockSize)
	totalBlocks := (size + bs - 1) / bs

	type pendingChunk struct {
		typ    uint16
		blocks uint32
		offset int64
		fill   [4]byte
	}
	var chunks []pendingChunk
	buf := make([]byte, bs)

	for b := int64(0); b < totalBlocks; b++ {
		off := b * bs
		clear(buf)
		n, err := r.ReadAt(buf, off)
		if err != nil && err != io.EOF {
			return err
		}
		_ = n

		allZero := true
		sameFill := true
		var fill [4]byte
		copy(fill[:], buf[:4])
		for i := 0; i < len(buf); i++ {
			if buf[i] != 0 {
				allZero = false
			}
			if buf[i] != fill[i%4] {
				sameFill = false
			}
		}

		var typ uint16 = ChunkTypeRaw
		if allZero {
			typ = ChunkTypeDontCare
		} else if sameFill {
			typ = ChunkTypeFill
		}

		if len(chunks) > 0 && chunks[len(chunks)-1].typ == typ &&
			(typ == ChunkTypeDontCare || (typ == ChunkTypeFill && chunks[len(chunks)-1].fill == fill)) {
			chunks[len(chunks)-1].blocks++
		} else {
			chunks = append(chunks, pendingChunk{
				typ:    typ,
				blocks: 1,
				offset: off,
				fill:   fill,
			})
		}
	}

	hdr := make([]byte, SparseHeaderSize)
	binary.LittleEndian.PutUint32(hdr[0:4], SparseHeaderMagic)
	binary.LittleEndian.PutUint16(hdr[4:6], 1)
	binary.LittleEndian.PutUint16(hdr[6:8], 0)
	binary.LittleEndian.PutUint16(hdr[8:10], SparseHeaderSize)
	binary.LittleEndian.PutUint16(hdr[10:12], ChunkHeaderSize)
	binary.LittleEndian.PutUint32(hdr[12:16], blockSize)
	binary.LittleEndian.PutUint32(hdr[16:20], uint32(totalBlocks))
	binary.LittleEndian.PutUint32(hdr[20:24], uint32(len(chunks)))
	if _, err := dst.Write(hdr); err != nil {
		return err
	}

	chBuf := make([]byte, ChunkHeaderSize)
	for _, c := range chunks {
		var totalSz uint32 = ChunkHeaderSize
		switch c.typ {
		case ChunkTypeRaw:
			totalSz += c.blocks * blockSize
		case ChunkTypeFill:
			totalSz += 4
		}
		binary.LittleEndian.PutUint16(chBuf[0:2], c.typ)
		binary.LittleEndian.PutUint16(chBuf[2:4], 0)
		binary.LittleEndian.PutUint32(chBuf[4:8], c.blocks)
		binary.LittleEndian.PutUint32(chBuf[8:12], totalSz)
		if _, err := dst.Write(chBuf); err != nil {
			return err
		}
		switch c.typ {
		case ChunkTypeRaw:
			dataSize := int64(c.blocks) * bs
			if _, err := io.CopyN(dst, io.NewSectionReader(r, c.offset, dataSize), dataSize); err != nil {
				return err
			}
		case ChunkTypeFill:
			if _, err := dst.Write(c.fill[:]); err != nil {
				return err
			}
		}
	}
	return nil
}
