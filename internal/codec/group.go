package codec

// Translated from MAME's src/lib/util/chdcodec.cpp (BSD-3-Clause, copyright
// Aaron Giles); see NOTICE.

import (
	"bytes"
	"encoding/binary"
	"math"

	"github.com/lcmps/chdman-go/internal/format"
)

// Group holds up to four compressors and picks the best per hunk, like
// chd_compressor_group. It is not safe for concurrent use.
type Group struct {
	hunkBytes   uint32
	compressors [4]Compressor
	audioOnly   [4]bool   // slots not worth running on a hunk of data sectors
	flacSlot    [4]bool   // generic FLAC slots, skipped on hunks unlike audio
	cd          *cdShared // work the CD codecs share per hunk, nil without them
	// storeCheck enables storing hunks that look incompressible without
	// trying any codec. CD codecs remove sync and ECC even from random
	// sectors, so a group with one does not use it.
	storeCheck bool
	scratch    []byte // compressor output buffer
	best       []byte // copy of the best result so far
}

// NewGroup creates a compressor for every non-empty tag.
func NewGroup(tags [4]format.CodecTag, hunkBytes uint32) (*Group, error) {
	g := &Group{hunkBytes: hunkBytes}
	for _, t := range tags {
		if isCDCodec(t) && checkCDHunk(hunkBytes) == nil {
			g.cd = newCDShared(hunkBytes)
			break
		}
	}
	hasGeneralCodec, hasNonFLAC := false, false
	for i, t := range tags {
		if t == format.CodecNone {
			continue
		}
		c, err := newCompressor(t, hunkBytes, g.cd)
		if err != nil {
			return nil, err
		}
		g.compressors[i] = c
		hasGeneralCodec = hasGeneralCodec || t != format.CodecCDFLAC
		hasNonFLAC = hasNonFLAC || t != format.CodecCDFLAC && t != format.CodecFLAC
	}
	// CD FLAC models audio and costs as much as the other codecs, so with
	// another codec to fall back on it is skipped for data sectors. FLAC is
	// skipped likewise on hunks whose samples prediction does not shrink.
	for i, t := range tags {
		g.audioOnly[i] = t == format.CodecCDFLAC && hasGeneralCodec
		g.flacSlot[i] = t == format.CodecFLAC && hasNonFLAC
	}
	g.storeCheck = g.cd == nil
	return g, nil
}

// isDataSectorHunk reports whether every frame of a CD hunk starts with the
// sync pattern of a data sector.
func isDataSectorHunk(hunk []byte) bool {
	if len(hunk) == 0 || len(hunk)%cdFrameSize != 0 {
		return false
	}
	for off := 0; off < len(hunk); off += cdFrameSize {
		if !bytes.Equal(hunk[off:off+len(cdSyncHeader)], cdSyncHeader[:]) {
			return false
		}
	}
	return true
}

// Best tries each useful codec and returns the map type (the codec slot, or
// format.CompNone) and the data to store. A codec result is used only if it
// is strictly smaller than hunkBytes and than every earlier slot's result;
// codec errors are swallowed, as in find_best_compressor. For CompNone, data
// is src itself. For a codec slot, data is owned by the group and valid only
// until the next call to Best.
func (g *Group) Best(src []byte) (mapType uint8, data []byte, err error) {
	mapType, data = format.CompNone, src
	best := int(g.hunkBytes)
	g.best = g.best[:0]
	if g.cd != nil {
		g.cd.next()
	}
	if g.storeCheck && looksIncompressible(src) {
		return mapType, data, nil
	}
	dataHunk := isDataSectorHunk(src)
	flacChecked, flacHelps := false, false
	for slot, c := range g.compressors {
		if c == nil || (dataHunk && g.audioOnly[slot]) {
			continue
		}
		if g.flacSlot[slot] {
			if !flacChecked {
				flacChecked, flacHelps = true, predictionShrinks(src)
			}
			if !flacHelps {
				continue
			}
		}
		out, cerr := c.Compress(g.scratch, src)
		if cerr != nil {
			continue
		}
		g.scratch = out[:0]
		if len(out) < best {
			best = len(out)
			mapType = uint8(slot)
			g.best = append(g.best[:0], out...)
			data = g.best
		}
	}
	return mapType, data, nil
}

func isCDCodec(t format.CodecTag) bool {
	switch t {
	case format.CodecCDZlib, format.CodecCDZstd, format.CodecCDLZMA, format.CodecCDFLAC:
		return true
	}
	return false
}

// looksIncompressible reports whether src is so close to random that no
// codec is likely to shrink it: its bytes are nearly uniform, at least 7.85
// bits of order-0 entropy, and few 4-byte sequences repeat, at most 20 per
// 4096 bytes. On game DVD images this stores the hunks no codec could
// shrink without trying them, and gives up about 0.001% of size on hunks a
// codec would have shrunk slightly.
func looksIncompressible(src []byte) bool {
	if len(src) < 4096 {
		return false // too small for the thresholds to hold
	}
	var hist [256]int
	for _, b := range src {
		hist[b]++
	}
	n := float64(len(src))
	var h float64
	for _, c := range hist {
		if c > 0 {
			p := float64(c) / n
			h -= p * math.Log2(p)
		}
	}
	if h < 7.85 {
		return false
	}
	maxRepeats := 20 * len(src) / 4096
	var table [1 << 12]int32
	for i := range table {
		table[i] = -1
	}
	repeats := 0
	for i := 0; i+4 <= len(src); i++ {
		v := binary.LittleEndian.Uint32(src[i:])
		k := (v * 2654435761) >> 20
		if j := table[k]; j >= 0 && binary.LittleEndian.Uint32(src[j:]) == v {
			if repeats++; repeats > maxRepeats {
				return false
			}
		}
		table[k] = int32(i)
	}
	return true
}

// predictionShrinks reports whether src, read as 16-bit stereo samples in
// either byte order, looks like audio: in both channels a first or second
// order prediction leaves a residual no larger than the samples. FLAC only
// wins on such hunks; on game DVD images skipping it elsewhere avoids most
// FLAC runs and gives up about 0.01% of size.
func predictionShrinks(src []byte) bool {
	return channelsPredictable(src, binary.LittleEndian) || channelsPredictable(src, binary.BigEndian)
}

func channelsPredictable(src []byte, order binary.ByteOrder) bool {
	frames := len(src) / 4
	for ch := range 2 {
		var s0, s1, s2 int64
		var p1, p2 int64
		for i := range frames {
			x := int64(int16(order.Uint16(src[4*i+2*ch:])))
			s0 += abs64(x)
			s1 += abs64(x - p1)
			s2 += abs64(x - 2*p1 + p2)
			p2, p1 = p1, x
		}
		if min(s1, s2) > max(s0, 1) {
			return false
		}
	}
	return true
}

func abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}
