package lzmaenc

// The parser follows the fast mode of LzmaEnc.c in the LZMA SDK (public domain).

import "bytes"

const (
	// Short matches far back cost more than the literals they replace. The
	// match finder hashes three bytes, so it reports length 2 only on a hash
	// collision; the length-3 limit is the one that usually applies.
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
	// Backing arrays for the match finder's pairs at the current position
	// and at the lookahead position.
	pairBufs [2][maxChainDepth]pair
}

// New returns an encoder whose matches reach at most dictSize bytes back.
// The decoder must use a dictionary at least that large.
func New(dictSize uint32) *Encoder {
	return &Encoder{dictSize: dictSize}
}

// Encode compresses src, appending the stream to dst[:0], and returns it.
//
// Each step makes the choices of GetOptimumFast in LzmaEnc.c. Two of its
// rules, trading a match for a much nearer one a byte shorter and emitting
// a literal so that a rep can follow, apply only when the current prices
// agree. A byte coded alone becomes a short rep when that is cheaper.
func (e *Encoder) Encode(dst, src []byte) []byte {
	w, mf := &e.w, &e.mf
	w.reset(dst[:0], src)
	mf.reset(src, e.dictSize)

	// next holds find(pos) when the lookahead already computed it.
	pairs, next := e.pairBufs[0][:0], e.pairBufs[1][:0]
	haveNext := false
	pos := 0
	for pos < len(src) {
		if haveNext {
			pairs, next, haveNext = next, pairs, false
		} else {
			pairs = mf.find(pos, pairs[:0])
		}
		mainLen, mainDist := longestPair(pairs)
		repLen, repIndex := e.longestRep(pos)

		if repLen >= niceLength {
			w.rep(repIndex, repLen)
			e.insertRange(pos, int(repLen))
			pos += int(repLen)
			continue
		}
		mf.insert(pos)
		if mainLen >= niceLength {
			w.match(mainDist, mainLen)
			e.insertRange(pos+1, int(mainLen)-1)
			pos += int(mainLen)
			continue
		}

		mainLen, mainDist = e.shortenMain(pos, pairs)
		if repLen >= minMatchLen && repWins(repLen, mainLen, mainDist) {
			w.rep(repIndex, repLen)
			e.insertRange(pos+1, int(repLen)-1)
			pos += int(repLen)
			continue
		}
		if mainLen < minMatchLen || len(src)-pos <= 2 {
			e.oneByte(pos)
			pos++
			continue
		}

		// Look one byte ahead: a literal goes first when the next position
		// starts a better match, or a rep covering the rest of this one.
		next = mf.find(pos+1, next[:0])
		nextLen, nextDist := longestPair(next)
		if nextLen >= minMatchLen && nextWins(nextLen, nextDist, mainLen, mainDist) ||
			e.repFollowWins(pos, mainLen, mainDist) {
			haveNext = true
			e.oneByte(pos)
			pos++
			continue
		}
		w.match(mainDist, mainLen)
		e.insertRange(pos+1, int(mainLen)-1)
		pos += int(mainLen)
	}
	return w.finish()
}

// oneByte codes src[pos] alone: as a short rep when the byte at rep0
// matches and that is cheaper, counting the state each choice leaves for
// the bytes after it, otherwise as a literal.
func (e *Encoder) oneByte(pos int) {
	w := &e.w
	if d := int(w.repDist(0)); d <= pos && w.src[pos] == w.src[pos-d] &&
		w.shortRepPrice()+w.followPrice(shortRepNextState[w.state]) <
			w.literalPrice()+w.followPrice(literalNextState[w.state]) {
		w.shortRep()
		return
	}
	w.literal()
}

// longestPair returns the last, longest pair, or zeros when there is none.
func longestPair(pairs []pair) (length, dist uint32) {
	if len(pairs) == 0 {
		return 0, 0
	}
	p := pairs[len(pairs)-1]
	return p.length, p.dist
}

// muchFarther reports whether distance far is so much larger than near that
// a match one byte shorter at near is likely the better choice (ChangePair
// in LzmaEnc.c, which works on 0-based distances).
func muchFarther(far, near uint32) bool {
	return (far-1)>>7 > near-1
}

// shortenMain picks the main match at pos from pairs: the longest, traded
// for the pair one byte shorter while that one is much nearer and, with the
// byte it leaves as a literal, no more expensive. Length 0 means none, or
// one too short for its distance to pay off.
func (e *Encoder) shortenMain(pos int, pairs []pair) (length, dist uint32) {
	w := &e.w
	k := len(pairs) - 1
	if k < 0 {
		return 0, 0
	}
	for k > 0 && pairs[k-1].length+1 == pairs[k].length && muchFarther(pairs[k].dist, pairs[k-1].dist) {
		short := pairs[k-1]
		shortPrice := w.matchPrice(short.dist, short.length) +
			w.literalPriceAt(pos+int(short.length), matchNextState[w.state], short.dist)
		if shortPrice > w.matchPrice(pairs[k].dist, pairs[k].length) {
			break
		}
		k--
	}
	length, dist = pairs[k].length, pairs[k].dist
	if length == 2 && dist >= maxDistLen2 || length == 3 && dist >= maxDistLen3 {
		return 0, 0
	}
	return length, dist
}

// repWins reports whether a rep match of repLen beats the main match. A rep
// within one byte always does; a far main match costs enough distance bits
// to lose to a rep up to two bytes shorter (0-based distance 2^9 and up) or
// three (2^15 and up).
func repWins(repLen, mainLen, mainDist uint32) bool {
	if repLen+1 >= mainLen {
		return true
	}
	d := mainDist - 1
	return repLen+2 >= mainLen && d >= 1<<9 || repLen+3 >= mainLen && d >= 1<<15
}

// nextWins reports whether the match at the next position beats the main
// match by enough to emit a literal first.
func nextWins(nextLen, nextDist, mainLen, mainDist uint32) bool {
	return nextLen >= mainLen && nextDist < mainDist ||
		nextLen == mainLen+1 && !muchFarther(nextDist, mainDist) ||
		nextLen > mainLen+1 ||
		nextLen+1 >= mainLen && mainLen >= 3 && muchFarther(mainDist, nextDist)
}

// repFollowWins reports whether a literal at pos followed by a rep match
// covering the rest of the main match, mainLen-1 bytes, is no more
// expensive than the main match. LzmaEnc.c takes that path whenever such a
// rep exists; here the prices must agree too.
func (e *Encoder) repFollowWins(pos int, mainLen, mainDist uint32) bool {
	w := &e.w
	src := w.src
	n := max(int(mainLen)-1, minMatchLen)
	at := pos + 1
	if at+n > len(src) {
		return false
	}
	cur := src[at : at+n]
	for i := range numReps {
		dist := int(w.repDist(i))
		if dist > at || !bytes.Equal(src[at-dist:at-dist+n], cur) {
			continue
		}
		if mainLen-1 < minMatchLen {
			return true // a two-byte rep for a two-byte match
		}
		return w.literalPrice()+w.repPriceAt(at, literalNextState[w.state], i, mainLen-1) <=
			w.matchPrice(mainDist, mainLen)
	}
	return false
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
