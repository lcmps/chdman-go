package lzmaenc

// Hash-chain match search in the spirit of the LZMA SDK's LzFind.c (public domain).

import "math"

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

// longest returns the longest match for the bytes at pos among the inserted
// positions before it, or length 0 if there is none. dist is the real
// 1-based distance back from pos, the convention streamWriter.match takes.
// Among equal lengths the nearest candidate wins.
func (m *matchFinder) longest(pos int) (length, dist uint32) {
	src := m.src
	maxLen := min(len(src)-pos, matchMax)
	if maxLen < hashMin {
		return 0, 0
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
			n := 0
			for n < maxLen && src[candPos+n] == cur[n] {
				n++
			}
			if n > best {
				best, dist = n, uint32(d)
				if n >= niceLength || n == maxLen {
					break
				}
			}
		}
		cand = m.prev[candPos]
	}
	if best < matchMin {
		return 0, 0
	}
	return uint32(best), dist
}
