// Package deflateenc implements a raw deflate (RFC 1951) encoder for CHD
// hunks.
//
// Hunks are small and independent, so the encoder keeps its tables between
// calls and invalidates them by moving a base offset instead of clearing
// them. It parses lazily like zlib, and codes each block as fixed, dynamic
// or stored Huffman, whichever is smallest. The stream always ends with a
// final block, as zlib's inflate with Z_FINISH requires.
package deflateenc

import (
	"encoding/binary"
	"math"
	"math/bits"
)

const (
	minMatch   = 3
	maxMatch   = 258
	windowSize = 1 << 15

	hashBits = 15

	// Search limits, chosen on CD and DVD game data, where they come out
	// within a few hundredths of a percent of zlib level 9 in size.
	maxChain = 96
	// goodLength cuts the search to a quarter once the previous position
	// already has a match this long, as zlib does.
	goodLength = 32
	// niceLength ends a search early.
	niceLength = 160
	// hashBytes is the shortest match searched for. Deflate allows three,
	// but on game data three-byte matches rarely pay for their distance
	// code, and hashing four bytes keeps hash chains short.
	hashBytes = 4

	// maxBlockTokens bounds a block, so that its Huffman codes follow the
	// data on large hunks. A CD hunk fits in one block: splitting it costs a
	// second header for little gain.
	maxBlockTokens = 1 << 16

	// After skipAfter positions in a row without a match, the encoder steps
	// over bytes without searching, one more byte per step every
	// 1<<skipShift further misses. On compressed game data this halves the
	// time for a few hundredths of a percent in size.
	skipAfter = 128
	skipShift = 5
)

// token is a literal (dist == 0, length holds the byte) or a match.
type token struct {
	length uint16
	dist   uint16
}

// Encoder compresses hunks into raw deflate streams. It is not safe for
// concurrent use.
type Encoder struct {
	src  []byte
	base int32 // value stored for position 0 of the current hunk
	head [1 << hashBits]int32
	prev []int32

	tokens []token
	w      bitWriter
	h      huffScratch
}

// New returns an Encoder.
func New() *Encoder { return &Encoder{} }

// hash4 hashes the four bytes at the start of b.
func hash4(b []byte) uint32 {
	return (binary.LittleEndian.Uint32(b) * 0x9E3779B1) >> (32 - hashBits)
}

// reset starts a new hunk without clearing the tables: entries below base
// belong to earlier hunks and count as empty.
func (e *Encoder) reset(src []byte) {
	next := int64(e.base) + int64(len(e.src))
	if e.base < 1 || next+int64(len(src)) > math.MaxInt32 {
		clear(e.head[:])
		next = 1
	}
	e.base = int32(next)
	e.src = src
	if cap(e.prev) < len(src) {
		e.prev = make([]int32, len(src))
	}
	e.prev = e.prev[:len(src)]
}

func (e *Encoder) insert(pos int) {
	if pos+hashBytes > len(e.src) {
		return
	}
	h := hash4(e.src[pos:])
	e.prev[pos] = e.head[h]
	e.head[h] = e.base + int32(pos)
}

// longest returns the longest match at pos, at least longer than prevLen,
// or length 0. Among equal lengths the nearest wins.
func (e *Encoder) longest(pos, prevLen int) (length, dist int) {
	src := e.src
	maxLen := min(len(src)-pos, maxMatch)
	if maxLen < hashBytes {
		return 0, 0
	}
	cur := src[pos : pos+maxLen]
	chain := maxChain
	if prevLen >= goodLength {
		chain >>= 2
	}
	best := max(prevLen, hashBytes-1)
	if best >= maxLen {
		return 0, 0
	}
	cand := e.prev[pos] // pos itself was just inserted
	for ; chain > 0 && cand >= e.base; chain-- {
		cp := int(cand - e.base)
		d := pos - cp
		if d > windowSize {
			break
		}
		if src[cp+best] == cur[best] && src[cp] == cur[0] {
			n := matchLen(src[cp:], cur)
			if n > best {
				best, length, dist = n, n, d
				if n >= niceLength || n == maxLen {
					break
				}
			}
		}
		cand = e.prev[cp]
	}
	return length, dist
}

// matchLen returns how many leading bytes a and b share, comparing at most
// len(b) bytes. a must be at least as long as b.
func matchLen(a, b []byte) int {
	a = a[:len(b)]
	n := 0
	for len(b)-n >= 8 {
		if x := binary.LittleEndian.Uint64(a[n:]) ^ binary.LittleEndian.Uint64(b[n:]); x != 0 {
			return n + bits.TrailingZeros64(x)>>3
		}
		n += 8
	}
	for n < len(b) && a[n] == b[n] {
		n++
	}
	return n
}

// Encode compresses src, appending the raw deflate stream to dst[:0], and
// returns it.
func (e *Encoder) Encode(dst, src []byte) []byte {
	e.reset(src)
	e.w.reset(dst[:0])
	e.tokens = e.tokens[:0]
	blockStart := 0 // first source byte of the pending block

	flush := func(end int, final bool) {
		e.writeBlock(e.tokens, src[blockStart:end], final)
		e.tokens = e.tokens[:0]
		blockStart = end
	}
	emitLiteral := func(b byte) { e.tokens = append(e.tokens, token{length: uint16(b)}) }
	emitMatch := func(length, dist int) {
		e.tokens = append(e.tokens, token{length: uint16(length), dist: uint16(dist)})
	}

	// zlib's deflate_slow: a match is emitted only once the next position
	// has no longer one; otherwise the byte goes out as a literal.
	prevLen, prevDist := 0, 0
	pending := false // a literal at pos-1 waits for the decision
	misses := 0      // positions in a row with no match
	pos := 0
	for pos < len(src) {
		e.insert(pos)
		length, dist := 0, 0
		if prevLen < niceLength {
			length, dist = e.longest(pos, prevLen)
		}
		if prevLen >= minMatch && length <= prevLen {
			emitMatch(prevLen, prevDist)
			end := pos - 1 + prevLen
			for p := pos + 1; p < end; p++ {
				e.insert(p)
			}
			pos = end
			prevLen, pending = 0, false
		} else {
			if pending {
				emitLiteral(src[pos-1])
			}
			pending = true
			prevLen, prevDist = length, dist
			pos++
			if length != 0 {
				misses = 0
			} else if misses++; misses > skipAfter {
				// A long run without matches: likely compressed data.
				// Step over bytes as literals, without searching or
				// hashing them, faster the longer the run.
				end := min(pos+(misses-skipAfter)>>skipShift, len(src))
				if end > pos {
					emitLiteral(src[pos-1])
					for ; pos < end; pos++ {
						emitLiteral(src[pos])
					}
					pending = false
				}
			}
		}
		if len(e.tokens) >= maxBlockTokens && pos < len(src) {
			end := pos
			if pending {
				end = pos - 1 // the waiting byte belongs to the next block
			}
			flush(end, false)
		}
	}
	if pending {
		emitLiteral(src[len(src)-1])
	}
	flush(len(src), true)
	return e.w.finish()
}
