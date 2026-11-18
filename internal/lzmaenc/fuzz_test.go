package lzmaenc

import (
	"bytes"
	"testing"
)

func FuzzEncode(f *testing.F) {
	f.Add([]byte{0})
	f.Add(make([]byte, 2048))
	f.Add(randomBytes(4096, 1))
	f.Add(textBytes(18816))
	f.Add(repeatedBlocks(19584))
	f.Add(bytes.Repeat([]byte("ab"), 300))
	f.Fuzz(func(t *testing.T, src []byte) {
		if len(src) == 0 {
			return // chdman never compresses an empty hunk
		}
		roundTrip(t, src, dictFor(len(src)))
	})
}
