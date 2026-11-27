package lzmaenc

// Translated from LzmaEnc.c of the LZMA SDK (public domain).

import "math/bits"

const (
	lc = 3
	pb = 2

	numStates       = 12
	numPosStatesMax = 1 << pb
	numLenToPos     = 4
	numPosSlotBits  = 6
	endPosModelIdx  = 14
	numFullDists    = 1 << (endPosModelIdx >> 1)
	numAlignBits    = 4
	numReps         = 4
	lenLowBits      = 3
	lenHighBits     = 8
	lenLowSymbols   = 1 << lenLowBits
	minMatchLen     = 2
	literalCoderLen = 0x300
)

var (
	literalNextState  = [numStates]byte{0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 4, 5}
	matchNextState    = [numStates]byte{7, 7, 7, 7, 7, 7, 7, 10, 10, 10, 10, 10}
	repNextState      = [numStates]byte{8, 8, 8, 8, 8, 8, 8, 11, 11, 11, 11, 11}
	shortRepNextState = [numStates]byte{9, 9, 9, 9, 9, 9, 9, 11, 11, 11, 11, 11}
)

// lenCoder holds the probabilities of one length coder.
type lenCoder struct {
	choice  uint16
	choice2 uint16
	low     [numPosStatesMax << lenLowBits]uint16
	mid     [numPosStatesMax << lenLowBits]uint16
	high    [1 << lenHighBits]uint16
}

func (l *lenCoder) reset() {
	l.choice, l.choice2 = probInit, probInit
	fill(l.low[:])
	fill(l.mid[:])
	fill(l.high[:])
}

// encode writes a match length minus minMatchLen.
func (l *lenCoder) encode(rc *rangeEncoder, sym uint32, posState uint32) {
	if sym < lenLowSymbols {
		rc.bit(&l.choice, 0)
		rc.bitTree(l.low[posState<<lenLowBits:], lenLowBits, sym)
		return
	}
	rc.bit(&l.choice, 1)
	sym -= lenLowSymbols
	if sym < lenLowSymbols {
		rc.bit(&l.choice2, 0)
		rc.bitTree(l.mid[posState<<lenLowBits:], lenLowBits, sym)
		return
	}
	rc.bit(&l.choice2, 1)
	rc.bitTree(l.high[:], lenHighBits, sym-lenLowSymbols)
}

func fill(p []uint16) {
	for i := range p {
		p[i] = probInit
	}
}

// streamWriter turns literals, matches and rep matches over src into a raw
// LZMA stream with lc=3, lp=0, pb=2. Operations must cover src exactly, in
// order.
type streamWriter struct {
	rc    rangeEncoder
	src   []byte
	pos   int
	state byte
	// reps holds rep0 to rep3 as distance minus one, as in the LZMA SDK.
	reps [numReps]uint32

	isMatch      [numStates << pb]uint16
	isRep        [numStates]uint16
	isRepG0      [numStates]uint16
	isRepG1      [numStates]uint16
	isRepG2      [numStates]uint16
	isRep0Long   [numStates << pb]uint16
	posSlot      [numLenToPos][1 << numPosSlotBits]uint16
	posSpecial   [numFullDists]uint16
	align        [1 << numAlignBits]uint16
	lenEnc       lenCoder
	repLenEnc    lenCoder
	literalProbs [literalCoderLen << lc]uint16
}

// reset starts a new stream over src, appending to out.
func (w *streamWriter) reset(out []byte, src []byte) {
	w.rc.reset(out)
	w.src = src
	w.pos = 0
	w.state = 0
	w.reps = [numReps]uint32{}
	fill(w.isMatch[:])
	fill(w.isRep[:])
	fill(w.isRepG0[:])
	fill(w.isRepG1[:])
	fill(w.isRepG2[:])
	fill(w.isRep0Long[:])
	for i := range w.posSlot {
		fill(w.posSlot[i][:])
	}
	fill(w.posSpecial[:])
	fill(w.align[:])
	w.lenEnc.reset()
	w.repLenEnc.reset()
	fill(w.literalProbs[:])
}

// repDist returns rep distance index as a real distance: 1 means the
// previous byte.
func (w *streamWriter) repDist(index int) uint32 { return w.reps[index] + 1 }

func (w *streamWriter) posState() uint32 { return uint32(w.pos) & (numPosStatesMax - 1) }

// literal encodes src[pos]. After a match state the byte at rep0 serves as
// extra context (a matched literal).
func (w *streamWriter) literal() {
	rc := &w.rc
	rc.bit(&w.isMatch[uint32(w.state)<<pb+w.posState()], 0)
	var prev uint32
	if w.pos > 0 {
		prev = uint32(w.src[w.pos-1])
	}
	probs := w.literalProbs[literalCoderLen*(prev>>(8-lc)):][:literalCoderLen]
	sym := uint32(w.src[w.pos]) | 0x100
	if w.state < 7 {
		for sym < 0x10000 {
			rc.bit(&probs[sym>>8], (sym>>7)&1)
			sym <<= 1
		}
	} else {
		matchByte := uint32(w.src[w.pos-int(w.reps[0])-1])
		offs := uint32(0x100)
		for sym < 0x10000 {
			matchByte <<= 1
			rc.bit(&probs[offs+(matchByte&offs)+(sym>>8)], (sym>>7)&1)
			sym <<= 1
			offs &^= matchByte ^ sym
		}
	}
	w.state = literalNextState[w.state]
	w.pos++
}

// match encodes a match of length (2 to 273) at dist, the real distance:
// 1 means the previous byte. The LZMA SDK stores dist-1 internally; so does
// this writer.
func (w *streamWriter) match(dist, length uint32) {
	rc := &w.rc
	posState := w.posState()
	rc.bit(&w.isMatch[uint32(w.state)<<pb+posState], 1)
	rc.bit(&w.isRep[w.state], 0)
	w.state = matchNextState[w.state]
	w.lenEnc.encode(rc, length-minMatchLen, posState)

	d := dist - 1
	slot := posSlot(d)
	rc.bitTree(w.posSlot[min(length-minMatchLen, numLenToPos-1)][:], numPosSlotBits, slot)
	if slot >= 4 {
		footer := int(slot>>1) - 1
		base := (2 | slot&1) << uint(footer)
		reduced := d - base
		if slot < endPosModelIdx {
			rc.reverseBitTree(w.posSpecial[base-slot:], footer, reduced)
		} else {
			rc.direct(reduced>>numAlignBits, footer-numAlignBits)
			rc.reverseBitTree(w.align[:], numAlignBits, reduced&(1<<numAlignBits-1))
		}
	}
	w.reps = [numReps]uint32{d, w.reps[0], w.reps[1], w.reps[2]}
	w.pos += int(length)
}

// posSlot returns the slot of a 0-based distance: its top two bits and
// their position.
func posSlot(d uint32) uint32 {
	if d < 4 {
		return d
	}
	n := uint32(bits.Len32(d)) - 1
	return n<<1 | (d>>(n-1))&1
}

// rep encodes a match of length (2 to 273) at distance reps[index], then
// moves that distance to the front.
func (w *streamWriter) rep(index int, length uint32) {
	rc := &w.rc
	posState := w.posState()
	rc.bit(&w.isMatch[uint32(w.state)<<pb+posState], 1)
	rc.bit(&w.isRep[w.state], 1)
	if index == 0 {
		rc.bit(&w.isRepG0[w.state], 0)
		rc.bit(&w.isRep0Long[uint32(w.state)<<pb+posState], 1)
	} else {
		rc.bit(&w.isRepG0[w.state], 1)
		if index == 1 {
			rc.bit(&w.isRepG1[w.state], 0)
		} else {
			rc.bit(&w.isRepG1[w.state], 1)
			rc.bit(&w.isRepG2[w.state], uint32(index-2))
		}
		d := w.reps[index]
		copy(w.reps[1:index+1], w.reps[:index])
		w.reps[0] = d
	}
	w.repLenEnc.encode(rc, length-minMatchLen, posState)
	w.state = repNextState[w.state]
	w.pos += int(length)
}

// shortRep encodes a single byte copied from rep0.
func (w *streamWriter) shortRep() {
	rc := &w.rc
	posState := w.posState()
	rc.bit(&w.isMatch[uint32(w.state)<<pb+posState], 1)
	rc.bit(&w.isRep[w.state], 1)
	rc.bit(&w.isRepG0[w.state], 0)
	rc.bit(&w.isRep0Long[uint32(w.state)<<pb+posState], 0)
	w.state = shortRepNextState[w.state]
	w.pos++
}

// finish flushes the range coder and returns the output.
func (w *streamWriter) finish() []byte {
	w.rc.flush()
	return w.rc.out
}
