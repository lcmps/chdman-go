package lzmaenc

// Hash-chain match search in the spirit of the LZMA SDK's LzFind.c (public domain).

import (
	"encoding/binary"
	"math"
	"math/bits"
)

const (
	matchMin = minMatchLen
	matchMax = 273

	// maxChainDepth bounds how many candidates one search visits.
	maxChainDepth = 48
	// niceLength ends a search early once a match this long is found.
	niceLength = 64

	hashBits = 16
	hashMin  = 3 // bytes hashed, so shorter matches are never found
)

// matchFinder finds earlier occurrences of the upcoming bytes in one hunk.
//
// head and prev store base+position, so a hunk's entries stay distinguishable
// from every earlier hunk's without clearing the tables: reset advances base
// past them and anything below base counts as empty.
type matchFinder struct {
	src      []byte
	dictSize uint32
	base     int32 // value stored for position 0 of the current hunk
	head     [1 << hashBits]int32
	prev     []int32
}

func hash3(b []byte) uint32 {
	v := uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16
	return (v * 0x9E3779B1) >> (32 - hashBits)
}

// reset starts a new hunk. prev is reallocated only when src outgrows it.
func (m *matchFinder) reset(src []byte, dictSize uint32) {
	next := int64(m.base) + int64(len(m.src))
	if m.base < 1 || next+int64(len(src)) > math.MaxInt32 {
		clear(m.head[:])
		next = 1
	}
	m.base = int32(next)
	m.src = src
	m.dictSize = dictSize
	if cap(m.prev) < len(src) {
		m.prev = make([]int32, len(src))
	}
	m.prev = m.prev[:len(src)]
}

// insert adds pos to its hash chain. Positions must be inserted in order.
func (m *matchFinder) insert(pos int) {
	if pos+hashMin > len(m.src) {
		return
	}
	h := hash3(m.src[pos:])
	m.prev[pos] = m.head[h]
	m.head[h] = m.base + int32(pos)
}

// pair is one match the finder reports: length bytes at distance dist.
type pair struct {
	length, dist uint32
}

// find appends to pairs the matches for the bytes at pos among the inserted
// positions before it, and returns the result. Lengths strictly increase
// along the list, and each pair's distance is the nearest reaching that
// length, so the last pair is the longest match. dist is the real 1-based
// distance back from pos, the convention streamWriter.match takes. pairs
// needs room for maxChainDepth entries to avoid allocating.
func (m *matchFinder) find(pos int, pairs []pair) []pair {
	src := m.src
	maxLen := min(len(src)-pos, matchMax)
	if maxLen < hashMin {
		return pairs
	}
	cur := src[pos : pos+maxLen]
	best := 0
	cand := m.head[hash3(cur)]
	for depth := 0; depth < maxChainDepth && cand >= m.base; depth++ {
		candPos := int(cand - m.base)
		d := pos - candPos
		if d > int(m.dictSize) {
			break // the chain only gets farther
		}
		if best == 0 || src[candPos+best] == cur[best] {
			n := matchLen(src[candPos:], cur)
			if n > best {
				best = n
				if n >= matchMin {
					pairs = append(pairs, pair{uint32(n), uint32(d)})
				}
				if n >= niceLength || n == maxLen {
					break
				}
			}
		}
		cand = m.prev[candPos]
	}
	return pairs
}

// longest returns the longest match at pos, or length 0 if there is none.
// Among equal lengths the nearest candidate wins.
func (m *matchFinder) longest(pos int) (length, dist uint32) {
	var buf [maxChainDepth]pair
	pairs := m.find(pos, buf[:0])
	if len(pairs) == 0 {
		return 0, 0
	}
	last := pairs[len(pairs)-1]
	return last.length, last.dist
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
