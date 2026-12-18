package codec

// Translated from MAME's src/lib/util/chdcodec.cpp (BSD-3-Clause, copyright
// Aaron Giles); see NOTICE.

import (
	"fmt"

	"github.com/lcmps/chdman-go/internal/chderr"
	"github.com/lcmps/chdman-go/internal/huffman"
)

type huffCompressor struct{ h *huffman.Coder8 }

func (c huffCompressor) Compress(dst, src []byte) ([]byte, error) {
	out, err := c.h.Encode(src)
	if err != nil {
		return nil, err
	}
	return append(dst[:0], out...), nil
}

type huffDecompressor struct{ h *huffman.Coder8 }

func (d huffDecompressor) Decompress(dst, src []byte) error {
	if err := d.h.Decode(src, dst); err != nil {
		return fmt.Errorf("%w: huff: %v", chderr.CorruptData, err)
	}
	return nil
}
