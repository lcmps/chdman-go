package codec

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"github.com/lcmps/chdman-go/internal/cdrom"
	"github.com/lcmps/chdman-go/internal/chderr"
	"github.com/lcmps/chdman-go/internal/flac"
	"github.com/lcmps/chdman-go/internal/format"
)

// Translated from MAME's src/lib/util/chdcodec.cpp (BSD-3-Clause, copyright
// Aaron Giles and contributors); see NOTICE.

const (
	cdSubcodeSize = 96
	cdFrameSize   = cdrom.SectorSize + cdSubcodeSize
)

// cdSyncHeader is the 12-byte sync pattern of a data sector.
var cdSyncHeader = [12]byte{0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0}

// cdHeaderSizes returns the number of ECC flag bytes and of base-length
// bytes in the header of a CD hunk of the given size.
func cdHeaderSizes(frames int, hunkBytes uint32) (ecc, lenBytes int) {
	lenBytes = 3
	if hunkBytes < 65536 {
		lenBytes = 2
	}
	return (frames + 7) / 8, lenBytes
}

func checkCDHunk(hunkBytes uint32) error {
	if hunkBytes == 0 || hunkBytes%cdFrameSize != 0 {
		return fmt.Errorf("codec: CD hunk size %d is not a multiple of %d", hunkBytes, cdFrameSize)
	}
	return nil
}

// cdSplit separates frames into audio-area bytes followed by subcode bytes.
func cdSplit(buf, src []byte, frames int) {
	for f := range frames {
		copy(buf[f*cdrom.SectorSize:], src[f*cdFrameSize:f*cdFrameSize+cdrom.SectorSize])
		copy(buf[frames*cdrom.SectorSize+f*cdSubcodeSize:], src[f*cdFrameSize+cdrom.SectorSize:(f+1)*cdFrameSize])
	}
}

// cdJoin is the inverse of cdSplit.
func cdJoin(dst, buf []byte, frames int) {
	for f := range frames {
		copy(dst[f*cdFrameSize:], buf[f*cdrom.SectorSize:(f+1)*cdrom.SectorSize])
		copy(dst[f*cdFrameSize+cdrom.SectorSize:], buf[frames*cdrom.SectorSize+f*cdSubcodeSize:][:cdSubcodeSize])
	}
}

// cdShared holds the work the CD codecs of one group share for a hunk: the
// hunk split into sector data and subcode, with verified sync and ECC
// removed, and the subcode compressed once per subcode codec. cdlz, cdzl
// and cdfl all compress the subcode with zlib, so a group of them runs it
// once. Subcode from bin/cue input is all zeros, and its compressed form is
// kept for the life of the cdShared.
type cdShared struct {
	frames   int
	gen      uint64 // the current hunk; bumped by next
	splitGen uint64 // the hunk buf and flags hold, 0 for none
	flags    []byte // ECC flag bits, one per frame
	buf      []byte // sector data of every frame, then every subcode
	sub      map[format.CodecTag]*cdSub
}

type cdSub struct {
	c    Compressor
	gen  uint64 // the hunk out belongs to
	out  []byte
	zero []byte // compressed all-zero subcode, nil until first seen
}

func newCDShared(hunkBytes uint32) *cdShared {
	frames := int(hunkBytes / cdFrameSize)
	ecc, _ := cdHeaderSizes(frames, hunkBytes)
	return &cdShared{
		frames: frames,
		gen:    1,
		flags:  make([]byte, ecc),
		buf:    make([]byte, hunkBytes),
		sub:    make(map[format.CodecTag]*cdSub),
	}
}

// next starts a new hunk, invalidating the shared results.
func (h *cdShared) next() { h.gen++ }

// split fills buf and flags from src once per hunk.
func (h *cdShared) split(src []byte) {
	if h.splitGen == h.gen {
		return
	}
	h.splitGen = h.gen
	clear(h.flags)
	cdSplit(h.buf, src, h.frames)
	for f := range h.frames {
		sector := h.buf[f*cdrom.SectorSize : (f+1)*cdrom.SectorSize]
		if bytes.Equal(sector[:len(cdSyncHeader)], cdSyncHeader[:]) && cdrom.ECCVerify(sector) {
			h.flags[f/8] |= 1 << (f % 8)
			clear(sector[:len(cdSyncHeader)])
			cdrom.ECCClear(sector)
		}
	}
}

// subcode returns the subcode of the split hunk compressed with tag. The
// result is owned by h and valid until the next hunk.
func (h *cdShared) subcode(tag format.CodecTag) ([]byte, error) {
	s := h.sub[tag]
	if s == nil {
		c, err := NewCompressor(tag, uint32(h.frames*cdSubcodeSize))
		if err != nil {
			return nil, err
		}
		s = &cdSub{c: c}
		h.sub[tag] = s
	}
	if s.gen == h.gen {
		return s.out, nil
	}
	src := h.buf[h.frames*cdrom.SectorSize:]
	zero := allZero(src)
	if zero && s.zero != nil {
		s.out, s.gen = s.zero, h.gen
		return s.out, nil
	}
	out, err := s.c.Compress(nil, src)
	if err != nil {
		return nil, err
	}
	if zero {
		s.zero = out
	}
	s.out, s.gen = out, h.gen
	return out, nil
}

func allZero(b []byte) bool {
	for len(b) >= 8 {
		if binary.LittleEndian.Uint64(b) != 0 {
			return false
		}
		b = b[8:]
	}
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

// cdCompressor is chd_cd_compressor: sector data and subcode are compressed
// separately; sectors with a valid sync header and ECC lose both and are
// flagged in the header instead.
type cdCompressor struct {
	hunkBytes uint32
	base      Compressor
	subTag    format.CodecTag
	hunk      *cdShared
	shared    bool // hunk belongs to a Group, which calls next
	baseOut   []byte
}

func newCDCompressor(baseTag, subTag format.CodecTag, hunkBytes uint32, hunk *cdShared) (Compressor, error) {
	if err := checkCDHunk(hunkBytes); err != nil {
		return nil, err
	}
	frames := hunkBytes / cdFrameSize
	base, err := NewCompressor(baseTag, frames*cdrom.SectorSize)
	if err != nil {
		return nil, err
	}
	shared := hunk != nil
	if !shared {
		hunk = newCDShared(hunkBytes)
	}
	return &cdCompressor{hunkBytes: hunkBytes, base: base, subTag: subTag, hunk: hunk, shared: shared}, nil
}

func (c *cdCompressor) Compress(dst, src []byte) ([]byte, error) {
	if len(src) != int(c.hunkBytes) {
		return nil, fmt.Errorf("codec: CD hunk is %d bytes, want %d", len(src), c.hunkBytes)
	}
	h := c.hunk
	if !c.shared {
		h.next()
	}
	h.split(src)
	frames := h.frames
	_, lenBytes := cdHeaderSizes(frames, uint32(len(src)))

	base, err := c.base.Compress(c.baseOut, h.buf[:frames*cdrom.SectorSize])
	if err != nil {
		return nil, err
	}
	c.baseOut = base[:0]
	if len(base) >= len(src) {
		return nil, fmt.Errorf("codec: CD base data does not compress")
	}
	sub, err := h.subcode(c.subTag)
	if err != nil {
		return nil, err
	}

	out := append(dst[:0], h.flags...)
	if lenBytes == 3 {
		out = append(out, byte(len(base)>>16), byte(len(base)>>8), byte(len(base)))
	} else {
		out = binary.BigEndian.AppendUint16(out, uint16(len(base)))
	}
	out = append(out, base...)
	return append(out, sub...), nil
}

// cdDecompressor is chd_cd_decompressor.
type cdDecompressor struct {
	base, sub Decompressor
	buf       []byte
}

func newCDDecompressor(baseTag, subTag format.CodecTag, hunkBytes uint32) (Decompressor, error) {
	if err := checkCDHunk(hunkBytes); err != nil {
		return nil, err
	}
	frames := hunkBytes / cdFrameSize
	base, err := NewDecompressor(baseTag, frames*cdrom.SectorSize)
	if err != nil {
		return nil, err
	}
	sub, err := NewDecompressor(subTag, frames*cdSubcodeSize)
	if err != nil {
		return nil, err
	}
	return &cdDecompressor{base: base, sub: sub, buf: make([]byte, hunkBytes)}, nil
}

func (d *cdDecompressor) Decompress(dst, src []byte) error {
	if len(dst) == 0 || len(dst) != len(d.buf) {
		return fmt.Errorf("codec: CD hunk is %d bytes, want %d", len(dst), len(d.buf))
	}
	frames := len(dst) / cdFrameSize
	eccBytes, lenBytes := cdHeaderSizes(frames, uint32(len(dst)))
	header := eccBytes + lenBytes
	if len(src) < header {
		return fmt.Errorf("%w: CD codec: %d byte input is shorter than its %d byte header", chderr.CorruptData, len(src), header)
	}
	var baseLen int
	if lenBytes == 3 {
		baseLen = int(src[eccBytes])<<16 | int(src[eccBytes+1])<<8 | int(src[eccBytes+2])
	} else {
		baseLen = int(binary.BigEndian.Uint16(src[eccBytes:]))
	}
	if header+baseLen > len(src) {
		return fmt.Errorf("%w: CD codec: base length %d exceeds input", chderr.CorruptData, baseLen)
	}

	if err := d.base.Decompress(d.buf[:frames*cdrom.SectorSize], src[header:header+baseLen]); err != nil {
		return err
	}
	if err := d.sub.Decompress(d.buf[frames*cdrom.SectorSize:], src[header+baseLen:]); err != nil {
		return err
	}
	cdJoin(dst, d.buf, frames)
	for f := range frames {
		if src[f/8]&(1<<(f%8)) != 0 {
			sector := dst[f*cdFrameSize : f*cdFrameSize+cdrom.SectorSize]
			copy(sector, cdSyncHeader[:])
			cdrom.ECCGenerate(sector)
		}
	}
	return nil
}

// cdFLACCompressor is chd_cd_flac_compressor: FLAC over the big-endian
// audio of every sector, followed by the deflated subcode. ECC is not
// touched.
type cdFLACCompressor struct {
	hunkBytes uint32
	hunk      *cdShared
	shared    bool
	samples   []int16
	enc       flac.Encoder
	audio     []byte
}

func newCDFLACCompressor(hunkBytes uint32, hunk *cdShared) (Compressor, error) {
	if err := checkCDHunk(hunkBytes); err != nil {
		return nil, err
	}
	frames := int(hunkBytes / cdFrameSize)
	shared := hunk != nil
	if !shared {
		hunk = newCDShared(hunkBytes)
	}
	return &cdFLACCompressor{
		hunkBytes: hunkBytes,
		hunk:      hunk,
		shared:    shared,
		samples:   make([]int16, frames*cdrom.SectorSize/2),
	}, nil
}

func (c *cdFLACCompressor) Compress(dst, src []byte) ([]byte, error) {
	if len(src) != int(c.hunkBytes) {
		return nil, fmt.Errorf("codec: CD hunk is %d bytes, want %d", len(src), c.hunkBytes)
	}
	h := c.hunk
	if !c.shared {
		h.next()
	}
	frames := len(src) / cdFrameSize
	for f := range frames {
		fr := src[f*cdFrameSize:]
		readSamples(c.samples[f*cdrom.SectorSize/2:(f+1)*cdrom.SectorSize/2], fr[:cdrom.SectorSize], binary.BigEndian)
	}
	audio, err := c.enc.Encode(c.audio, c.samples, int(cdFlacBlockSize(uint32(frames*cdrom.SectorSize))))
	if err != nil {
		return nil, err
	}
	c.audio = audio
	h.split(src)
	sub, err := h.subcode(format.CodecZlib)
	if err != nil {
		return nil, err
	}
	if len(audio)+len(sub) >= len(src) {
		return nil, fmt.Errorf("codec: CD FLAC data does not compress")
	}
	return append(append(dst[:0], audio...), sub...), nil
}

// cdFLACDecompressor is chd_cd_flac_decompressor.
type cdFLACDecompressor struct {
	sub     Decompressor
	samples []int16
	subcode []byte
}

func newCDFLACDecompressor(hunkBytes uint32) (Decompressor, error) {
	if err := checkCDHunk(hunkBytes); err != nil {
		return nil, err
	}
	frames := int(hunkBytes / cdFrameSize)
	return &cdFLACDecompressor{
		sub:     newDeflateDecompressor(),
		samples: make([]int16, frames*cdrom.SectorSize/2),
		subcode: make([]byte, frames*cdSubcodeSize),
	}, nil
}

func (d *cdFLACDecompressor) Decompress(dst, src []byte) error {
	frames := len(dst) / cdFrameSize
	if frames*cdFrameSize != len(dst) || len(d.samples) != frames*cdrom.SectorSize/2 {
		return fmt.Errorf("codec: CD hunk is %d bytes, want %d", len(dst), len(d.samples)/(cdrom.SectorSize/2)*cdFrameSize)
	}
	used, err := flac.Decode(src, d.samples, int(cdFlacBlockSize(uint32(frames*cdrom.SectorSize))))
	if err != nil {
		return err
	}
	if err := d.sub.Decompress(d.subcode, src[used:]); err != nil {
		return err
	}
	for f := range frames {
		fr := dst[f*cdFrameSize:]
		writeSamples(fr[:cdrom.SectorSize], d.samples[f*cdrom.SectorSize/2:(f+1)*cdrom.SectorSize/2], binary.BigEndian)
		copy(fr[cdrom.SectorSize:cdFrameSize], d.subcode[f*cdSubcodeSize:])
	}
	return nil
}
