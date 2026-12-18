package lzmaenc

// Translated from the range encoder in LzmaEnc.c of the LZMA SDK (public domain).

const (
	probInit          = 1 << (bitModelTotalBits - 1)
	bitModelTotalBits = 11
	bitModelTotal     = 1 << bitModelTotalBits
	moveBits          = 5
	topValue          = 1 << 24
)

// rangeEncoder is the LZMA range encoder. It appends to out.
type rangeEncoder struct {
	low       uint64
	rng       uint32
	cache     byte
	cacheSize int64
	out       []byte
}

// reset prepares the encoder to append a new stream to out.
func (rc *rangeEncoder) reset(out []byte) {
	rc.low = 0
	rc.rng = 0xFFFFFFFF
	rc.cache = 0
	rc.cacheSize = 0
	rc.out = out
}

func (rc *rangeEncoder) shiftLow() {
	low := uint32(rc.low)
	high := byte(rc.low >> 32)
	rc.low = uint64(low << 8)
	if low < 0xFF000000 || high != 0 {
		rc.out = append(rc.out, rc.cache+high)
		rc.cache = byte(low >> 24)
		if rc.cacheSize == 0 {
			return
		}
		high += 0xFF
		for ; rc.cacheSize > 0; rc.cacheSize-- {
			rc.out = append(rc.out, high)
		}
		return
	}
	rc.cacheSize++
}

// flush writes out the pending bytes. It emits exactly five shiftLow steps
// and nothing after them: chdman rejects streams with trailing bytes.
func (rc *rangeEncoder) flush() {
	for range 5 {
		rc.shiftLow()
	}
}

// bit encodes b (0 or 1) with the adaptive probability *p.
func (rc *rangeEncoder) bit(p *uint16, b uint32) {
	prob := uint32(*p)
	bound := (rc.rng >> bitModelTotalBits) * prob
	if b == 0 {
		rc.rng = bound
		*p = uint16(prob + (bitModelTotal-prob)>>moveBits)
	} else {
		rc.low += uint64(bound)
		rc.rng -= bound
		*p = uint16(prob - prob>>moveBits)
	}
	if rc.rng < topValue {
		rc.rng <<= 8
		rc.shiftLow()
	}
}

// direct encodes the low n bits of v, most significant first, at fixed
// probability one half.
func (rc *rangeEncoder) direct(v uint32, n int) {
	for n--; n >= 0; n-- {
		rc.rng >>= 1
		rc.low += uint64(rc.rng & -((v >> uint(n)) & 1))
		if rc.rng < topValue {
			rc.rng <<= 8
			rc.shiftLow()
		}
	}
}

// bitTree encodes the low bits of v most significant first, walking the tree
// in probs (indexed from 1).
func (rc *rangeEncoder) bitTree(probs []uint16, bits int, v uint32) {
	m := uint32(1)
	for i := bits - 1; i >= 0; i-- {
		b := (v >> uint(i)) & 1
		rc.bit(&probs[m], b)
		m = m<<1 | b
	}
}

// reverseBitTree encodes the low bits of v least significant first.
func (rc *rangeEncoder) reverseBitTree(probs []uint16, bits int, v uint32) {
	m := uint32(1)
	for ; bits > 0; bits-- {
		b := v & 1
		v >>= 1
		rc.bit(&probs[m], b)
		m = m<<1 | b
	}
}

// literalBits encodes the 8 bits of a literal, sym being the byte plus
// 0x100, most significant first through the tree in probs. It works on
// local copies of the coder state, since literals are the most common
// thing coded. A match of zero codes a plain literal. Otherwise its low 8
// bits are the byte at rep0, bit 16 marks it present, and the
// probabilities follow the matched-literal layout until the first bit that
// differs from it.
func (rc *rangeEncoder) literalBits(probs []uint16, sym, match uint32) {
	low, rng := rc.low, rc.rng
	offs := uint32(0x100)
	if match == 0 {
		offs = 0
	}
	for sym < 0x10000 {
		var p *uint16
		if offs != 0 {
			match <<= 1
			p = &probs[offs+(match&offs)+(sym>>8)]
		} else {
			p = &probs[sym>>8]
		}
		prob := uint32(*p)
		bound := (rng >> bitModelTotalBits) * prob
		if (sym>>7)&1 == 0 {
			rng = bound
			*p = uint16(prob + (bitModelTotal-prob)>>moveBits)
		} else {
			low += uint64(bound)
			rng -= bound
			*p = uint16(prob - prob>>moveBits)
		}
		if rng < topValue {
			rng <<= 8
			rc.low = low
			rc.shiftLow()
			low = rc.low
		}
		sym <<= 1
		offs &^= match ^ sym
	}
	rc.low, rc.rng = low, rng
}
