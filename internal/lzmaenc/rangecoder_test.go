package lzmaenc

import (
	"bytes"
	"math/rand"
	"testing"
)

func TestFlushOfNothingIsFiveZeroBytes(t *testing.T) {
	var rc rangeEncoder
	rc.reset(nil)
	rc.flush()
	if want := []byte{0, 0, 0, 0, 0}; !bytes.Equal(rc.out, want) {
		t.Fatalf("flush of nothing = %v, want %v", rc.out, want)
	}
}

func TestStreamStartsWithZero(t *testing.T) {
	var rc rangeEncoder
	rc.reset(nil)
	p := uint16(probInit)
	for i := 0; i < 64; i++ {
		rc.bit(&p, uint32(i&1))
	}
	rc.flush()
	if rc.out[0] != 0 {
		t.Fatalf("first byte = %#x, want 0", rc.out[0])
	}
}

// testDecoder is a range decoder written from the LZMA format description,
// independent of rangeEncoder.
type testDecoder struct {
	in   []byte
	pos  int
	rng  uint32
	code uint32
}

func newTestDecoder(in []byte) *testDecoder {
	d := &testDecoder{in: in, rng: 0xFFFFFFFF}
	d.pos = 1 // the first byte is always zero
	for i := 0; i < 4; i++ {
		d.code = d.code<<8 | uint32(d.next())
	}
	return d
}

func (d *testDecoder) next() byte {
	b := d.in[d.pos]
	d.pos++
	return b
}

func (d *testDecoder) normalize() {
	if d.rng < 1<<24 {
		d.rng <<= 8
		d.code = d.code<<8 | uint32(d.next())
	}
}

func (d *testDecoder) bit(p *uint16) uint32 {
	bound := (d.rng >> 11) * uint32(*p)
	var b uint32
	if d.code < bound {
		d.rng = bound
		*p += (2048 - *p) >> 5
	} else {
		d.rng -= bound
		d.code -= bound
		*p -= *p >> 5
		b = 1
	}
	d.normalize()
	return b
}

func (d *testDecoder) direct(n int) uint32 {
	var v uint32
	for ; n > 0; n-- {
		d.rng >>= 1
		var b uint32
		if d.code >= d.rng {
			d.code -= d.rng
			b = 1
		}
		v = v<<1 | b
		d.normalize()
	}
	return v
}

func (d *testDecoder) bitTree(probs []uint16, bits int) uint32 {
	m := uint32(1)
	for i := 0; i < bits; i++ {
		m = m<<1 | d.bit(&probs[m])
	}
	return m - 1<<bits
}

func (d *testDecoder) reverseBitTree(probs []uint16, bits int) uint32 {
	m := uint32(1)
	var v uint32
	for i := 0; i < bits; i++ {
		b := d.bit(&probs[m])
		m = m<<1 | b
		v |= b << i
	}
	return v
}

func newProbs(n int) []uint16 {
	p := make([]uint16, n)
	for i := range p {
		p[i] = probInit
	}
	return p
}

type op struct {
	kind int // 0 bit, 1 direct, 2 bitTree, 3 reverseBitTree
	ctx  int // probability index for bit ops
	n    int
	v    uint32
}

func TestRangeCoderMatchesReferenceDecoder(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	const nCtx = 4
	var ops []op
	for len(ops) < 100000 {
		switch k := rnd.Intn(10); {
		case k < 6:
			// Skewed contexts: context 0 is almost always 1, creating long
			// runs that exercise carry propagation.
			ctx := rnd.Intn(nCtx)
			var v uint32
			switch ctx {
			case 0:
				if rnd.Intn(200) != 0 {
					v = 1
				}
			case 1:
				if rnd.Intn(200) == 0 {
					v = 1
				}
			default:
				v = uint32(rnd.Intn(2))
			}
			ops = append(ops, op{kind: 0, ctx: ctx, v: v})
		case k < 8:
			n := 1 + rnd.Intn(26)
			ops = append(ops, op{kind: 1, n: n, v: rnd.Uint32() & (1<<n - 1)})
		case k < 9:
			n := 1 + rnd.Intn(8)
			ops = append(ops, op{kind: 2, n: n, v: rnd.Uint32() & (1<<n - 1)})
		default:
			n := 1 + rnd.Intn(8)
			ops = append(ops, op{kind: 3, n: n, v: rnd.Uint32() & (1<<n - 1)})
		}
	}
	// A final long run of ones in a highly skewed context.
	for i := 0; i < 5000; i++ {
		ops = append(ops, op{kind: 0, ctx: 0, v: 1})
	}

	var rc rangeEncoder
	rc.reset(nil)
	ep := newProbs(nCtx)
	et, er := newProbs(1<<8), newProbs(1<<8)
	for _, o := range ops {
		switch o.kind {
		case 0:
			rc.bit(&ep[o.ctx], o.v)
		case 1:
			rc.direct(o.v, o.n)
		case 2:
			rc.bitTree(et, o.n, o.v)
		case 3:
			rc.reverseBitTree(er, o.n, o.v)
		}
	}
	rc.flush()

	d := newTestDecoder(rc.out)
	dp := newProbs(nCtx)
	dt, dr := newProbs(1<<8), newProbs(1<<8)
	for i, o := range ops {
		var got uint32
		switch o.kind {
		case 0:
			got = d.bit(&dp[o.ctx])
		case 1:
			got = d.direct(o.n)
		case 2:
			got = d.bitTree(dt, o.n)
		case 3:
			got = d.reverseBitTree(dr, o.n)
		}
		if got != o.v {
			t.Fatalf("op %d (kind %d, n %d): decoded %d, want %d", i, o.kind, o.n, got, o.v)
		}
	}
	if d.pos != len(rc.out) {
		t.Fatalf("decoder consumed %d of %d bytes", d.pos, len(rc.out))
	}
}
