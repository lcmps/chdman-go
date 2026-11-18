package lzmaenc

// The parser follows the fast mode of LzmaEnc.c in the LZMA SDK (public domain).

const (
	// Short matches far back cost more than the literals they replace. The
	// match finder hashes three bytes and never reports length 2, so only
	// the length-3 limit applies today; the length-2 one guards a finder
	// that does.
	maxDistLen2 = 128
	maxDistLen3 = 1 << 14
)

// Encoder compresses CHD hunks into raw LZMA streams. It keeps its tables
// between calls to avoid allocation, but each stream is independent of the
// previous one. An Encoder is not safe for concurrent use.
type Encoder struct {
	dictSize uint32
	w        streamWriter
	mf       matchFinder
}

// New returns an encoder whose matches reach at most dictSize bytes back.
// The decoder must use a dictionary at least that large.
func New(dictSize uint32) *Encoder {
	return &Encoder{dictSize: dictSize}
}

// Encode compresses src, appending the stream to dst[:0], and returns it.
func (e *Encoder) Encode(dst, src []byte) []byte {
	w, mf := &e.w, &e.mf
	w.reset(dst[:0], src)
	mf.reset(src, e.dictSize)

	// next caches longest(pos) when the lookahead already computed it.
	var nextLen, nextDist uint32
	haveNext := false
	pos := 0
	for pos < len(src) {
		var mainLen, mainDist uint32
		if haveNext {
			mainLen, mainDist, haveNext = nextLen, nextDist, false
		} else {
			mainLen, mainDist = e.longest(pos)
		}

		if repLen, repIndex := e.longestRep(pos); repLen >= minMatchLen && repLen+1 >= mainLen {
			w.rep(repIndex, repLen)
			e.insertRange(pos, int(repLen))
			pos += int(repLen)
			continue
		}

		mf.insert(pos)
		if mainLen < minMatchLen {
			w.literal()
			pos++
			continue
		}
		if pos+1 < len(src) {
			nextLen, nextDist = e.longest(pos + 1)
			if nextLen > mainLen {
				haveNext = true
				w.literal()
				pos++
				continue
			}
		}
		w.match(mainDist, mainLen)
		e.insertRange(pos+1, int(mainLen)-1)
		pos += int(mainLen)
	}
	return w.finish()
}

// longest returns the match finder's best match at pos, or length 0 when it
// is too short for its distance to pay off.
func (e *Encoder) longest(pos int) (length, dist uint32) {
	length, dist = e.mf.longest(pos)
	if length == 2 && dist >= maxDistLen2 || length == 3 && dist >= maxDistLen3 {
		return 0, 0
	}
	return length, dist
}

// longestRep returns the longest match at pos at one of the four recent
// distances, preferring the lower index among equal lengths. Length 0 means
// none matches two bytes.
func (e *Encoder) longestRep(pos int) (length uint32, index int) {
	src := e.w.src
	limit := min(len(src)-pos, matchMax)
	if limit < minMatchLen {
		return 0, 0
	}
	cur := src[pos : pos+limit]
	for i := range numReps {
		dist := int(e.w.repDist(i))
		if dist > pos {
			continue
		}
		prev := src[pos-dist:]
		n := 0
		for n < limit && prev[n] == cur[n] {
			n++
		}
		if uint32(n) > length {
			length, index = uint32(n), i
		}
	}
	return length, index
}

// insertRange registers n positions starting at pos with the match finder.
func (e *Encoder) insertRange(pos, n int) {
	for i := pos; i < pos+n; i++ {
		e.mf.insert(i)
	}
}
