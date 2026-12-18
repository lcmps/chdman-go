// Package lzmadec decodes the raw LZMA streams of CHD hunks.
//
// A stream has no header, lc=3 lp=0 pb=2, and decodes to a size known in
// advance. As in chdman, which calls LzmaDec_DecodeToBuf with
// LZMA_FINISH_END, a stream is accepted only if it fills the output exactly
// and its last byte is the last one the decoder reads, with or without an
// end marker after the data.
package lzmadec

// Translated from LzmaDec.c and the LzmaSpec.cpp reference decoder of the
// LZMA SDK (public domain).

import "errors"

// ErrCorrupt reports a stream that is not a valid encoding of a hunk of the
// requested size.
var ErrCorrupt = errors.New("lzmadec: corrupt stream")

const (
	lc        = 3
	pb        = 2
	numStates = 12
	posStates = 1 << pb

	lenLowBits  = 3
	lenMidBits  = 3
	lenHighBits = 8

	numLenToPosStates  = 4
	numAlignBits       = 4
	endPosModelIndex   = 14
	numFullDistances   = 1 << (endPosModelIndex >> 1)
	numPosSlotBits     = 6
	matchMinLen        = 2
	litStateSize       = 0x300
	bitModelTotalBits  = 11
	bitModelTotal      = 1 << bitModelTotalBits
	moveBits           = 5
	topValue           = 1 << 24
	probInit           = bitModelTotal / 2
	endMarkerDistance  = 0xFFFFFFFF
	minLiteralNextMove = 7 // states below this follow a literal
)

type lenProbs struct {
	choice, choice2 uint16
	low             [posStates][1 << lenLowBits]uint16
	mid             [posStates][1 << lenMidBits]uint16
	high            [1 << lenHighBits]uint16
}

type probs struct {
	literal    [litStateSize << lc]uint16
	isMatch    [numStates << pb]uint16
	isRep      [numStates]uint16
	isRepG0    [numStates]uint16
	isRepG1    [numStates]uint16
	isRepG2    [numStates]uint16
	isRep0Long [numStates << pb]uint16
	posSlot    [numLenToPosStates][1 << numPosSlotBits]uint16
	posSpecial [1 + numFullDistances - endPosModelIndex]uint16
	align      [1 << numAlignBits]uint16
	lenCoder   lenProbs
	repLen     lenProbs
}

// initialProbs holds every probability at one half; Decode starts each hunk
// from a copy.
var initialProbs = func() (p probs) {
	fill := func(s []uint16) {
		for i := range s {
			s[i] = probInit
		}
	}
	fill(p.literal[:])
	fill(p.isMatch[:])
	fill(p.isRep[:])
	fill(p.isRepG0[:])
	fill(p.isRepG1[:])
	fill(p.isRepG2[:])
	fill(p.isRep0Long[:])
	for i := range p.posSlot {
		fill(p.posSlot[i][:])
	}
	fill(p.posSpecial[:])
	fill(p.align[:])
	for _, l := range []*lenProbs{&p.lenCoder, &p.repLen} {
		l.choice, l.choice2 = probInit, probInit
		for i := range l.low {
			fill(l.low[i][:])
			fill(l.mid[i][:])
		}
		fill(l.high[:])
	}
	return p
}()

// Decoder decodes hunks. It holds no state between calls that affects the
// result; reusing one only saves allocation. It is not safe for concurrent
// use.
type Decoder struct {
	p   probs
	src []byte
	pos int // next byte of src to read; may run past len(src) on bad input
	rng uint32
	cod uint32
}

// bit decodes one bit with the adaptive probability *p.
func (d *Decoder) bit(p *uint16) uint32 {
	v := uint32(*p)
	bound := (d.rng >> bitModelTotalBits) * v
	var b uint32
	if d.cod < bound {
		d.rng = bound
		*p = uint16(v + (bitModelTotal-v)>>moveBits)
	} else {
		d.rng -= bound
		d.cod -= bound
		*p = uint16(v - v>>moveBits)
		b = 1
	}
	if d.rng < topValue {
		d.normalize()
	}
	return b
}

// normalize shifts in the next input byte. Reading past the end shifts in
// zeros and is caught by the final length check. It is kept out of line so
// that bit stays small enough to inline.
//
//go:noinline
func (d *Decoder) normalize() {
	d.rng <<= 8
	d.cod = d.cod<<8 | uint32(d.next())
}

// next returns the next input byte, or zero past the end.
func (d *Decoder) next() byte {
	var c byte
	if d.pos < len(d.src) {
		c = d.src[d.pos]
	}
	d.pos++
	return c
}

func (d *Decoder) bitTree(probs []uint16, bits uint) uint32 {
	m := uint32(1)
	for range bits {
		m = m<<1 | d.bit(&probs[m])
	}
	return m - 1<<bits
}

func (d *Decoder) reverseBitTree(probs []uint16, bits uint) uint32 {
	m, sym := uint32(1), uint32(0)
	for i := range bits {
		b := d.bit(&probs[m])
		m = m<<1 | b
		sym |= b << i
	}
	return sym
}

func (d *Decoder) direct(bits uint) uint32 {
	var res uint32
	for range bits {
		d.rng >>= 1
		d.cod -= d.rng
		t := 0 - d.cod>>31 // all ones if cod went negative
		d.cod += d.rng & t
		res = res<<1 + t + 1
		if d.rng < topValue {
			d.normalize()
		}
	}
	return res
}

func (d *Decoder) length(l *lenProbs, posState uint32) uint32 {
	if d.bit(&l.choice) == 0 {
		return d.bitTree(l.low[posState][:], lenLowBits)
	}
	if d.bit(&l.choice2) == 0 {
		return 1<<lenLowBits + d.bitTree(l.mid[posState][:], lenMidBits)
	}
	return 1<<lenLowBits + 1<<lenMidBits + d.bitTree(l.high[:], lenHighBits)
}

// distance decodes a match distance minus one for a match of length
// matchMinLen+length.
func (d *Decoder) distance(length uint32) uint32 {
	slot := d.bitTree(d.p.posSlot[min(length, numLenToPosStates-1)][:], numPosSlotBits)
	if slot < 4 {
		return slot
	}
	bits := uint(slot>>1 - 1)
	dist := (2 | slot&1) << bits
	if slot < endPosModelIndex {
		return dist + d.reverseBitTree(d.p.posSpecial[dist-slot:], bits)
	}
	dist += d.direct(bits-numAlignBits) << numAlignBits
	return dist + d.reverseBitTree(d.p.align[:], numAlignBits)
}

// Decode fills dst with the stream in src. It returns ErrCorrupt unless src
// decodes to exactly len(dst) bytes and is consumed exactly.
func (d *Decoder) Decode(dst, src []byte) error {
	if len(src) < 5 || src[0] != 0 {
		return ErrCorrupt
	}
	d.p = initialProbs
	d.src = src
	d.pos = 5
	d.rng = 0xFFFFFFFF
	d.cod = uint32(src[1])<<24 | uint32(src[2])<<16 | uint32(src[3])<<8 | uint32(src[4])

	var state, rep0, rep1, rep2, rep3 uint32
	out := 0
	for out < len(dst) {
		posState := uint32(out) & (posStates - 1)
		if d.bit(&d.p.isMatch[state<<pb+posState]) == 0 {
			var prev uint32
			if out > 0 {
				prev = uint32(dst[out-1])
			}
			lit := d.p.literal[litStateSize*(prev>>(8-lc)):][:litStateSize]
			// The literal loops are the hottest code, so they work on the
			// range coder in locals instead of through d.bit.
			sym := uint32(1)
			rng, cod := d.rng, d.cod
			if state >= minLiteralNextMove {
				match := uint32(dst[out-int(rep0)-1])
				for sym < 0x100 {
					mb := match >> 7 & 1
					match <<= 1
					p := &lit[(1+mb)<<8+sym]
					v := uint32(*p)
					bound := (rng >> bitModelTotalBits) * v
					var b uint32
					if cod < bound {
						rng = bound
						*p = uint16(v + (bitModelTotal-v)>>moveBits)
					} else {
						rng -= bound
						cod -= bound
						*p = uint16(v - v>>moveBits)
						b = 1
					}
					if rng < topValue {
						rng <<= 8
						cod = cod<<8 | uint32(d.next())
					}
					sym = sym<<1 | b
					if mb != b {
						break
					}
				}
			}
			for sym < 0x100 {
				p := &lit[sym]
				v := uint32(*p)
				bound := (rng >> bitModelTotalBits) * v
				if cod < bound {
					rng = bound
					*p = uint16(v + (bitModelTotal-v)>>moveBits)
					sym <<= 1
				} else {
					rng -= bound
					cod -= bound
					*p = uint16(v - v>>moveBits)
					sym = sym<<1 | 1
				}
				if rng < topValue {
					rng <<= 8
					cod = cod<<8 | uint32(d.next())
				}
			}
			d.rng, d.cod = rng, cod
			dst[out] = byte(sym)
			out++
			state = literalNext[state]
			continue
		}

		var length uint32
		if d.bit(&d.p.isRep[state]) != 0 {
			if out == 0 {
				return ErrCorrupt
			}
			if d.bit(&d.p.isRepG0[state]) == 0 {
				if d.bit(&d.p.isRep0Long[state<<pb+posState]) == 0 {
					if int(rep0) >= out {
						return ErrCorrupt
					}
					state = shortRepNext[state]
					dst[out] = dst[out-int(rep0)-1]
					out++
					continue
				}
			} else {
				var dist uint32
				if d.bit(&d.p.isRepG1[state]) == 0 {
					dist = rep1
				} else {
					if d.bit(&d.p.isRepG2[state]) == 0 {
						dist = rep2
					} else {
						dist = rep3
						rep3 = rep2
					}
					rep2 = rep1
				}
				rep1 = rep0
				rep0 = dist
			}
			length = d.length(&d.p.repLen, posState)
			state = repNext[state]
		} else {
			rep3, rep2, rep1 = rep2, rep1, rep0
			length = d.length(&d.p.lenCoder, posState)
			state = matchNext[state]
			rep0 = d.distance(length)
			if rep0 == endMarkerDistance {
				return ErrCorrupt // the data ends before the hunk does
			}
		}
		n := int(length) + matchMinLen
		if int(rep0) >= out || n > len(dst)-out {
			return ErrCorrupt
		}
		from := out - int(rep0) - 1
		if int(rep0)+1 >= n {
			copy(dst[out:out+n], dst[from:from+n])
		} else {
			for i := range n {
				dst[out+i] = dst[from+i]
			}
		}
		out += n
	}

	if d.cod != 0 && !d.endMarker(uint32(out)&(posStates-1), state) {
		return ErrCorrupt
	}
	if d.pos != len(src) {
		return ErrCorrupt
	}
	return nil
}

// endMarker reports whether the stream continues with an end marker, which
// LzmaDec accepts after the data when the range coder has not ended at zero.
func (d *Decoder) endMarker(posState, state uint32) bool {
	if d.bit(&d.p.isMatch[state<<pb+posState]) == 0 || d.bit(&d.p.isRep[state]) != 0 {
		return false
	}
	length := d.length(&d.p.lenCoder, posState)
	return d.distance(length) == endMarkerDistance
}

var (
	literalNext  = [numStates]uint32{0, 0, 0, 0, 1, 2, 3, 4, 5, 6, 4, 5}
	matchNext    = [numStates]uint32{7, 7, 7, 7, 7, 7, 7, 10, 10, 10, 10, 10}
	repNext      = [numStates]uint32{8, 8, 8, 8, 8, 8, 8, 11, 11, 11, 11, 11}
	shortRepNext = [numStates]uint32{9, 9, 9, 9, 9, 9, 9, 11, 11, 11, 11, 11}
)
