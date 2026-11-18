package codec

import (
	"os"
	"testing"

	"github.com/lcmps/chdman-go/internal/format"
	"github.com/lcmps/chdman-go/internal/testsupport/testimg"
)

// BenchmarkLZMAHunk compresses one CD hunk (8 frames of 2352 bytes plus
// subcode) of Mixed test content.
func BenchmarkLZMAHunk(b *testing.B) {
	const hunkBytes = 18816
	iso := testimg.ISO(b, b.TempDir(), 16, testimg.Mixed)
	data, err := os.ReadFile(iso)
	if err != nil {
		b.Fatal(err)
	}
	src := data[:hunkBytes]
	c, err := NewCompressor(format.CodecLZMA, hunkBytes)
	if err != nil {
		b.Fatal(err)
	}
	var dst []byte
	b.ReportAllocs()
	b.SetBytes(hunkBytes)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if dst, err = c.Compress(dst, src); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(len(dst)), "compressed-B")
}
