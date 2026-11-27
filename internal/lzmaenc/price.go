package lzmaenc

// Bit prices translated from LzmaEnc.c of the LZMA SDK (public domain).

const (
	// moveReducingBits drops low probability bits when indexing the table.
	moveReducingBits = 4
	// bitPriceShiftBits is the price resolution: one bit costs 1<<4.
	bitPriceShiftBits = 4
)

// priceTable holds the cost of coding a bit, by probability.
type priceTable [bitModelTotal >> moveReducingBits]uint32

// prices is shared read-only by every encoder.
var prices = newPriceTable()

// newPriceTable computes -log2(p) in fixed point, as LzmaEnc_InitPriceTables.
func newPriceTable() *priceTable {
	var t priceTable
	for i := range t {
		w := uint32(i)<<moveReducingBits + 1<<(moveReducingBits-1)
		bitCount := uint32(0)
		for range bitPriceShiftBits {
			w *= w
			bitCount <<= 1
			for w >= 1<<16 {
				w >>= 1
				bitCount++
			}
		}
		t[i] = bitModelTotalBits<<bitPriceShiftBits - 15 - bitCount
	}
	return &t
}

// bitPrice returns the cost of coding bit b with probability p of a 0.
// LzmaEnc.c prices a 1 at probability 2047-p; this uses the exact 2048-p,
// so an even bit costs the same either way.
func (t *priceTable) bitPrice(p uint16, b uint32) uint32 {
	q := uint32(p)
	if b != 0 {
		q = bitModelTotal - q
	}
	return t[q>>moveReducingBits]
}

// literalPrice returns the cost of coding src[pos] as a literal now.
func (w *streamWriter) literalPrice() uint32 {
	return w.literalPriceAt(w.pos, w.state, w.reps[0]+1)
}

// literalPriceAt returns the cost of coding src[pos] as a literal in state,
// with rep0 at distance rep0 (the real distance), using the current
// probabilities.
func (w *streamWriter) literalPriceAt(pos int, state byte, rep0 uint32) uint32 {
	var prev uint32
	if pos > 0 {
		prev = uint32(w.src[pos-1])
	}
	probs := w.literalProbs[literalCoderLen*(prev>>(8-lc)):][:literalCoderLen]
	posState := uint32(pos) & (numPosStatesMax - 1)
	price := prices.bitPrice(w.isMatch[uint32(state)<<pb+posState], 0)
	sym := uint32(w.src[pos]) | 0x100
	if state < 7 {
		for sym < 0x10000 {
			price += prices.bitPrice(probs[sym>>8], (sym>>7)&1)
			sym <<= 1
		}
		return price
	}
	matchByte := uint32(w.src[pos-int(rep0)])
	offs := uint32(0x100)
	for sym < 0x10000 {
		matchByte <<= 1
		price += prices.bitPrice(probs[offs+(matchByte&offs)+(sym>>8)], (sym>>7)&1)
		sym <<= 1
		offs &^= matchByte ^ sym
	}
	return price
}

// followPrice estimates the cost of the bytes after a one-byte operation
// that leaves state: the next byte as a literal, then the isMatch bits of
// literals at the two positions after it. A short rep and a literal leave
// different states, so what follows can tip the choice between them.
func (w *streamWriter) followPrice(state byte) uint32 {
	price := uint32(0)
	for k := 1; k <= 3 && w.pos+k < len(w.src); k++ {
		at := w.pos + k
		if k == 1 {
			price += w.literalPriceAt(at, state, w.reps[0]+1)
		} else {
			posState := uint32(at) & (numPosStatesMax - 1)
			price += prices.bitPrice(w.isMatch[uint32(state)<<pb+posState], 0)
		}
		state = literalNextState[state]
	}
	return price
}

// shortRepPrice returns the cost of coding src[pos] as a short rep now.
func (w *streamWriter) shortRepPrice() uint32 {
	posState := w.posState()
	return prices.bitPrice(w.isMatch[uint32(w.state)<<pb+posState], 1) +
		prices.bitPrice(w.isRep[w.state], 1) +
		prices.bitPrice(w.isRepG0[w.state], 0) +
		prices.bitPrice(w.isRep0Long[uint32(w.state)<<pb+posState], 0)
}

// bitTreePrice returns the cost of rangeEncoder.bitTree coding v.
func bitTreePrice(probs []uint16, bits int, v uint32) uint32 {
	price := uint32(0)
	m := uint32(1)
	for i := bits - 1; i >= 0; i-- {
		b := (v >> uint(i)) & 1
		price += prices.bitPrice(probs[m], b)
		m = m<<1 | b
	}
	return price
}

// reverseBitTreePrice returns the cost of rangeEncoder.reverseBitTree.
func reverseBitTreePrice(probs []uint16, bits int, v uint32) uint32 {
	price := uint32(0)
	m := uint32(1)
	for ; bits > 0; bits-- {
		b := v & 1
		v >>= 1
		price += prices.bitPrice(probs[m], b)
		m = m<<1 | b
	}
	return price
}

// price returns the cost of lenCoder.encode coding sym.
func (l *lenCoder) price(sym, posState uint32) uint32 {
	if sym < lenLowSymbols {
		return prices.bitPrice(l.choice, 0) + bitTreePrice(l.low[posState<<lenLowBits:], lenLowBits, sym)
	}
	price := prices.bitPrice(l.choice, 1)
	sym -= lenLowSymbols
	if sym < lenLowSymbols {
		return price + prices.bitPrice(l.choice2, 0) + bitTreePrice(l.mid[posState<<lenLowBits:], lenLowBits, sym)
	}
	return price + prices.bitPrice(l.choice2, 1) + bitTreePrice(l.high[:], lenHighBits, sym-lenLowSymbols)
}

// matchPrice returns the cost of coding a match of length at dist (the real
// distance) now.
func (w *streamWriter) matchPrice(dist, length uint32) uint32 {
	posState := w.posState()
	price := prices.bitPrice(w.isMatch[uint32(w.state)<<pb+posState], 1) +
		prices.bitPrice(w.isRep[w.state], 0) +
		w.lenEnc.price(length-minMatchLen, posState)
	d := dist - 1
	slot := posSlot(d)
	price += bitTreePrice(w.posSlot[min(length-minMatchLen, numLenToPos-1)][:], numPosSlotBits, slot)
	if slot >= 4 {
		footer := int(slot>>1) - 1
		base := (2 | slot&1) << uint(footer)
		reduced := d - base
		if slot < endPosModelIdx {
			price += reverseBitTreePrice(w.posSpecial[base-slot:], footer, reduced)
		} else {
			price += uint32(footer-numAlignBits)<<bitPriceShiftBits +
				reverseBitTreePrice(w.align[:], numAlignBits, reduced&(1<<numAlignBits-1))
		}
	}
	return price
}

// repPriceAt returns the cost of coding a rep match of length at rep index
// at pos in state, using the current probabilities.
func (w *streamWriter) repPriceAt(pos int, state byte, index int, length uint32) uint32 {
	posState := uint32(pos) & (numPosStatesMax - 1)
	price := prices.bitPrice(w.isMatch[uint32(state)<<pb+posState], 1) +
		prices.bitPrice(w.isRep[state], 1)
	switch index {
	case 0:
		price += prices.bitPrice(w.isRepG0[state], 0) + prices.bitPrice(w.isRep0Long[uint32(state)<<pb+posState], 1)
	case 1:
		price += prices.bitPrice(w.isRepG0[state], 1) + prices.bitPrice(w.isRepG1[state], 0)
	default:
		price += prices.bitPrice(w.isRepG0[state], 1) + prices.bitPrice(w.isRepG1[state], 1) +
			prices.bitPrice(w.isRepG2[state], uint32(index-2))
	}
	return price + w.repLenEnc.price(length-minMatchLen, posState)
}
