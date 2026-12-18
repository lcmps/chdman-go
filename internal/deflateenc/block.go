package deflateenc

import (
	"encoding/binary"
	"math/bits"
	"slices"
)

const (
	numLitLen    = 286
	numDist      = 30
	numCodeLen   = 19
	endOfBlock   = 256
	maxCodeBits  = 15
	maxCLenBits  = 7
	maxStoredLen = 65535
)

// bitWriter writes deflate's LSB-first bit stream.
type bitWriter struct {
	out   []byte
	acc   uint64
	nbits uint
}

func (w *bitWriter) reset(dst []byte) { *w = bitWriter{out: dst} }

// bits writes the low n bits of v; n is at most 16.
func (w *bitWriter) bits(v uint32, n uint) {
	w.acc |= uint64(v) << w.nbits
	w.nbits += n
	if w.nbits >= 48 {
		w.out = binary.LittleEndian.AppendUint64(w.out, w.acc)
		w.out = w.out[:len(w.out)-2]
		w.acc >>= 48
		w.nbits -= 48
	}
}

// align pads to a byte boundary with zero bits and writes the bytes held.
func (w *bitWriter) align() {
	for w.nbits > 0 {
		w.out = append(w.out, byte(w.acc))
		w.acc >>= 8
		w.nbits = max(w.nbits, 8) - 8
	}
	w.acc = 0
}

func (w *bitWriter) finish() []byte {
	w.align()
	return w.out
}

// Length and distance codes, from RFC 1951 section 3.2.5.
var (
	lengthBase = [29]uint16{3, 4, 5, 6, 7, 8, 9, 10, 11, 13, 15, 17, 19, 23, 27, 31,
		35, 43, 51, 59, 67, 83, 99, 115, 131, 163, 195, 227, 258}
	lengthExtra = [29]uint8{0, 0, 0, 0, 0, 0, 0, 0, 1, 1, 1, 1, 2, 2, 2, 2,
		3, 3, 3, 3, 4, 4, 4, 4, 5, 5, 5, 5, 0}
	distBase = [30]uint16{1, 2, 3, 4, 5, 7, 9, 13, 17, 25, 33, 49, 65, 97, 129, 193,
		257, 385, 513, 769, 1025, 1537, 2049, 3073, 4097, 6145, 8193, 12289, 16385, 24577}
	distExtra = [30]uint8{0, 0, 0, 0, 1, 1, 2, 2, 3, 3, 4, 4, 5, 5, 6, 6,
		7, 7, 8, 8, 9, 9, 10, 10, 11, 11, 12, 12, 13, 13}

	// lengthCode maps length-3 to its code minus 257.
	lengthCode [256]uint8
	// distCodeLow maps distance-1 below 256 to its code; distCodeHigh maps
	// (distance-1)>>7 for the rest.
	distCodeLow, distCodeHigh [256]uint8

	codeLenOrder = [numCodeLen]uint8{16, 17, 18, 0, 8, 7, 9, 6, 10, 5, 11, 4, 12, 3, 13, 2, 14, 1, 15}

	fixedLit  [numLitLen + 2]huffCode
	fixedDist [32]huffCode
)

// huffCode is a code already bit-reversed for LSB-first output.
type huffCode struct {
	code uint16
	len  uint8
}

func init() {
	for c := range 29 {
		n := 1 << lengthExtra[c]
		for i := range n {
			if l := int(lengthBase[c]) - 3 + i; l < 256 {
				lengthCode[l] = uint8(c)
			}
		}
	}
	lengthCode[255] = 28 // 258 has its own code
	for c := range 30 {
		for i := range 1 << distExtra[c] {
			d := int(distBase[c]) - 1 + i
			if d < 256 {
				distCodeLow[d] = uint8(c)
			} else {
				distCodeHigh[d>>7] = uint8(c)
			}
		}
	}
	var lens [numLitLen + 2]uint8
	for i := range lens {
		switch {
		case i < 144:
			lens[i] = 8
		case i < 256:
			lens[i] = 9
		case i < 280:
			lens[i] = 7
		default:
			lens[i] = 8
		}
	}
	canonical(lens[:], fixedLit[:])
	var dl [32]uint8
	for i := range dl {
		dl[i] = 5
	}
	canonical(dl[:], fixedDist[:])
}

func distCode(d int) int {
	d--
	if d < 256 {
		return int(distCodeLow[d])
	}
	return int(distCodeHigh[d>>7])
}

// canonical assigns deflate's canonical codes for lens to codes.
func canonical(lens []uint8, codes []huffCode) {
	var count [maxCodeBits + 1]uint16
	for _, l := range lens {
		count[l]++
	}
	count[0] = 0
	var next [maxCodeBits + 1]uint16
	code := uint16(0)
	for l := 1; l <= maxCodeBits; l++ {
		code = (code + count[l-1]) << 1
		next[l] = code
	}
	for i, l := range lens {
		if l == 0 {
			codes[i] = huffCode{}
			continue
		}
		c := next[l]
		next[l]++
		codes[i] = huffCode{code: bits.Reverse16(c) >> (16 - l), len: l}
	}
}

// huffScratch holds per-block work space.
type huffScratch struct {
	litFreq  [numLitLen]uint32
	distFreq [numDist]uint32
	clFreq   [numCodeLen]uint32
	litLen   [numLitLen]uint8
	distLen  [numDist]uint8
	clLen    [numCodeLen]uint8
	lit      [numLitLen]huffCode
	dist     [numDist]huffCode
	cl       [numCodeLen]huffCode
	sorted   []uint64
	depth    []uint32
	rle      []uint8 // code length symbols, each followed by its extra value
	combined [numLitLen + numDist]uint8
}

// buildLengths sets lens to length-limited Huffman code lengths for freq.
// At least two symbols get a code, so the code is complete as zlib's inflate
// requires.
func (h *huffScratch) buildLengths(freq []uint32, lens []uint8, limit int) {
	clear(lens)
	h.sorted = h.sorted[:0]
	for i, f := range freq {
		if f != 0 {
			h.sorted = append(h.sorted, uint64(f)<<16|uint64(i))
		}
	}
	for i := 0; len(h.sorted) < 2; i++ {
		if freq[i] == 0 {
			h.sorted = append(h.sorted, uint64(i)) // frequency 0 sorts first
		}
	}
	slices.Sort(h.sorted)
	n := len(h.sorted)
	a := slices.Grow(h.depth[:0], n)[:n]
	for i, v := range h.sorted {
		a[i] = uint32(v >> 16)
	}
	minimumRedundancy(a)

	// Count codes per length, folding longer ones into the limit, then
	// rebalance until the code is complete (zlib and miniz do the same).
	var count [maxCodeBits + 1]int
	for _, d := range a {
		count[min(int(d), limit)]++
	}
	total := 0
	for l := 1; l <= limit; l++ {
		total += count[l] << (limit - l)
	}
	for total > 1<<limit {
		count[limit]--
		for l := limit - 1; l > 0; l-- {
			if count[l] != 0 {
				count[l]--
				count[l+1] += 2
				break
			}
		}
		total--
	}
	// Longest codes go to the least frequent symbols.
	i := 0
	for l := limit; l > 0; l-- {
		for range count[l] {
			lens[h.sorted[i]&0xffff] = uint8(l)
			i++
		}
	}
	h.depth = a
}

// minimumRedundancy turns ascending weights into code lengths in place
// (Moffat and Katajainen, "In-place calculation of minimum-redundancy
// codes"). len(a) is at least 2; a zero weight is treated as one.
func minimumRedundancy(a []uint32) {
	n := len(a)
	for i := range a {
		a[i] = max(a[i], 1)
	}
	a[0] += a[1]
	root, leaf := 0, 2
	for next := 1; next < n-1; next++ {
		if leaf >= n || a[root] < a[leaf] {
			a[next] = a[root]
			a[root] = uint32(next)
			root++
		} else {
			a[next] = a[leaf]
			leaf++
		}
		if leaf >= n || (root < next && a[root] < a[leaf]) {
			a[next] += a[root]
			a[root] = uint32(next)
			root++
		} else {
			a[next] += a[leaf]
			leaf++
		}
	}
	a[n-2] = 0
	for next := n - 3; next >= 0; next-- {
		a[next] = a[a[next]] + 1
	}
	avail, used, depth := 1, 0, uint32(0)
	root, next := n-2, n-1
	for avail > 0 {
		for root >= 0 && a[root] == depth {
			used++
			root--
		}
		for avail > used {
			a[next] = depth
			next--
			avail--
		}
		avail, depth, used = 2*used, depth+1, 0
	}
}

// writeBlock codes tokens, which cover raw, as one deflate block of
// whichever type is smallest.
func (e *Encoder) writeBlock(tokens []token, raw []byte, final bool) {
	h := &e.h
	clear(h.litFreq[:])
	clear(h.distFreq[:])
	extraBits := 0
	for _, t := range tokens {
		if t.dist == 0 {
			h.litFreq[t.length]++
			continue
		}
		lc := lengthCode[t.length-3]
		dc := distCode(int(t.dist))
		h.litFreq[257+int(lc)]++
		h.distFreq[dc]++
		extraBits += int(lengthExtra[lc]) + int(distExtra[dc])
	}
	h.litFreq[endOfBlock] = 1

	fixedBits := 3 + extraBits
	for i, f := range h.litFreq {
		fixedBits += int(f) * int(fixedLit[i].len)
	}
	for _, f := range h.distFreq {
		fixedBits += int(f) * 5
	}

	h.buildLengths(h.litFreq[:], h.litLen[:], maxCodeBits)
	h.buildLengths(h.distFreq[:], h.distLen[:], maxCodeBits)
	hlit, hdist, hclen, headerBits := h.dynamicHeader()
	dynBits := 3 + headerBits + extraBits
	for i, f := range h.litFreq {
		dynBits += int(f) * int(h.litLen[i])
	}
	for i, f := range h.distFreq {
		dynBits += int(f) * int(h.distLen[i])
	}

	// Stored: each chunk of up to 65535 bytes costs a 3-bit header, padding
	// and 4 bytes of lengths; count the padding as at most 7 bits.
	chunks := max(1, (len(raw)+maxStoredLen-1)/maxStoredLen)
	storedBits := chunks*(3+7+32) + 8*len(raw)

	fin := uint32(0)
	if final {
		fin = 1
	}
	w := &e.w
	switch {
	case storedBits < fixedBits && storedBits < dynBits:
		for c := 0; c < chunks; c++ {
			n := min(len(raw), maxStoredLen)
			last := uint32(0)
			if c == chunks-1 {
				last = fin
			}
			w.bits(last, 3) // BTYPE 00
			w.align()
			w.out = binary.LittleEndian.AppendUint16(w.out, uint16(n))
			w.out = binary.LittleEndian.AppendUint16(w.out, ^uint16(n))
			w.out = append(w.out, raw[:n]...)
			raw = raw[n:]
		}
		return
	case fixedBits <= dynBits:
		w.bits(fin|1<<1, 3)
		writeTokens(w, tokens, fixedLit[:], fixedDist[:])
	default:
		w.bits(fin|2<<1, 3)
		canonical(h.litLen[:], h.lit[:])
		canonical(h.distLen[:], h.dist[:])
		h.writeDynamicHeader(w, hlit, hdist, hclen)
		writeTokens(w, tokens, h.lit[:], h.dist[:])
	}
}

func writeTokens(w *bitWriter, tokens []token, lit, dist []huffCode) {
	for _, t := range tokens {
		if t.dist == 0 {
			c := lit[t.length]
			w.bits(uint32(c.code), uint(c.len))
			continue
		}
		lc := int(lengthCode[t.length-3])
		c := lit[257+lc]
		w.bits(uint32(c.code), uint(c.len))
		if n := lengthExtra[lc]; n != 0 {
			w.bits(uint32(t.length-lengthBase[lc]), uint(n))
		}
		dc := distCode(int(t.dist))
		c = dist[dc]
		w.bits(uint32(c.code), uint(c.len))
		if n := distExtra[dc]; n != 0 {
			w.bits(uint32(t.dist-distBase[dc]), uint(n))
		}
	}
	c := lit[endOfBlock]
	w.bits(uint32(c.code), uint(c.len))
}

// dynamicHeader run-length codes the literal/length and distance code
// lengths, builds the code length code, and returns the header's counts and
// size in bits.
func (h *huffScratch) dynamicHeader() (hlit, hdist, hclen, nbits int) {
	hlit = numLitLen
	for hlit > 257 && h.litLen[hlit-1] == 0 {
		hlit--
	}
	hdist = numDist
	for hdist > 1 && h.distLen[hdist-1] == 0 {
		hdist--
	}
	n := copy(h.combined[:], h.litLen[:hlit])
	n += copy(h.combined[n:], h.distLen[:hdist])
	lens := h.combined[:n]

	clear(h.clFreq[:])
	h.rle = h.rle[:0]
	for i := 0; i < len(lens); {
		l := lens[i]
		run := 1
		for i+run < len(lens) && lens[i+run] == l {
			run++
		}
		i += run
		if l == 0 {
			for run >= 11 {
				r := min(run, 138)
				h.rle = append(h.rle, 18, uint8(r-11))
				h.clFreq[18]++
				run -= r
			}
			if run >= 3 {
				h.rle = append(h.rle, 17, uint8(run-3))
				h.clFreq[17]++
				run = 0
			}
		} else {
			h.rle = append(h.rle, l, 0)
			h.clFreq[l]++
			run--
			for run >= 3 {
				r := min(run, 6)
				h.rle = append(h.rle, 16, uint8(r-3))
				h.clFreq[16]++
				run -= r
			}
		}
		for range run {
			h.rle = append(h.rle, l, 0)
			h.clFreq[l]++
		}
	}
	h.buildLengths(h.clFreq[:], h.clLen[:], maxCLenBits)
	hclen = numCodeLen
	for hclen > 4 && h.clLen[codeLenOrder[hclen-1]] == 0 {
		hclen--
	}
	nbits = 5 + 5 + 4 + 3*hclen
	for i, f := range h.clFreq {
		nbits += int(f) * int(h.clLen[i])
	}
	nbits += 2*int(h.clFreq[16]) + 3*int(h.clFreq[17]) + 7*int(h.clFreq[18])
	return hlit, hdist, hclen, nbits
}

func (h *huffScratch) writeDynamicHeader(w *bitWriter, hlit, hdist, hclen int) {
	canonical(h.clLen[:], h.cl[:])
	w.bits(uint32(hlit-257), 5)
	w.bits(uint32(hdist-1), 5)
	w.bits(uint32(hclen-4), 4)
	for _, s := range codeLenOrder[:hclen] {
		w.bits(uint32(h.clLen[s]), 3)
	}
	for i := 0; i < len(h.rle); i += 2 {
		s, x := h.rle[i], h.rle[i+1]
		c := h.cl[s]
		w.bits(uint32(c.code), uint(c.len))
		switch s {
		case 16:
			w.bits(uint32(x), 2)
		case 17:
			w.bits(uint32(x), 3)
		case 18:
			w.bits(uint32(x), 7)
		}
	}
}
