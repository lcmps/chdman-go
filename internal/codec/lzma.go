package codec

// Translated from MAME's src/lib/util/chdcodec.cpp (BSD-3-Clause, copyright
// Aaron Giles); see NOTICE.

import (
	"fmt"

	"github.com/lcmps/chdman-go/internal/chderr"
	"github.com/lcmps/chdman-go/internal/lzmadec"
	"github.com/lcmps/chdman-go/internal/lzmaenc"
)

// LZMADictSize returns the dictionary size chdman's level 8 encoder uses
// for hunks of n bytes (LzmaEncProps_Normalize with reduceSize = n).
func LZMADictSize(n uint32) uint32 {
	const levelDict = 1 << 26 // level 8
	const reduceMin = 1 << 12
	if levelDict > n {
		return max(n, reduceMin)
	}
	return levelDict
}

// lzmaCompressor emits a raw LZMA stream (no 13-byte .lzma header, no end
// marker), matching chd_lzma_compressor.
type lzmaCompressor struct {
	enc *lzmaenc.Encoder
}

func newLZMACompressor(hunkBytes uint32) *lzmaCompressor {
	return &lzmaCompressor{enc: lzmaenc.New(LZMADictSize(hunkBytes))}
}

func (c *lzmaCompressor) Compress(dst, src []byte) ([]byte, error) {
	return c.enc.Encode(dst, src), nil
}

// lzmaDecompressor decodes a raw LZMA stream, matching chd_lzma_decompressor.
type lzmaDecompressor struct {
	dec lzmadec.Decoder
}

func newLZMADecompressor(uint32) *lzmaDecompressor {
	return &lzmaDecompressor{}
}

func (d *lzmaDecompressor) Decompress(dst, src []byte) error {
	if err := d.dec.Decode(dst, src); err != nil {
		return fmt.Errorf("%w: lzma: %v", chderr.CorruptData, err)
	}
	return nil
}
