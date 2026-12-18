package codec

// Translated from MAME's src/lib/util/chdcodec.cpp (BSD-3-Clause, copyright
// Aaron Giles); see NOTICE.

import (
	"bytes"
	"fmt"
	"io"

	"github.com/klauspost/compress/flate"

	"github.com/lcmps/chdman-go/internal/chderr"
	"github.com/lcmps/chdman-go/internal/deflateenc"
)

// deflateCompressor produces a raw deflate stream, as chd_zlib_compressor
// does, with an encoder tuned for speed on hunks. Its output differs from
// zlib's but decodes the same.
type deflateCompressor struct {
	e *deflateenc.Encoder
}

func newDeflateCompressor() (*deflateCompressor, error) {
	return &deflateCompressor{e: deflateenc.New()}, nil
}

func (c *deflateCompressor) Compress(dst, src []byte) ([]byte, error) {
	return c.e.Encode(dst, src), nil
}

type deflateDecompressor struct {
	r io.ReadCloser
}

func newDeflateDecompressor() *deflateDecompressor { return &deflateDecompressor{} }

func (d *deflateDecompressor) Decompress(dst, src []byte) error {
	br := bytes.NewReader(src)
	if d.r == nil {
		d.r = flate.NewReader(br)
	} else if err := d.r.(flate.Resetter).Reset(br, nil); err != nil {
		return err
	}
	if _, err := io.ReadFull(d.r, dst); err != nil {
		return fmt.Errorf("%w: zlib: %v", chderr.CorruptData, err)
	}
	// Like inflate in chdman, require the stream to end exactly with the hunk.
	var extra [1]byte
	if n, err := d.r.Read(extra[:]); n != 0 || err != io.EOF {
		return fmt.Errorf("%w: zlib: stream does not end with the hunk", chderr.CorruptData)
	}
	return nil
}
