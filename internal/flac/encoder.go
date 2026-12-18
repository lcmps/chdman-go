package flac

import (
	"errors"
	"math/bits"
)

// bitWriter accumulates bits MSB first.
type bitWriter struct {
	buf  []byte
	acc  uint64
	nacc int // pending bits in acc
	n    int // total bits written
}

// put appends the low n bits (0 <= n <= 32) of v.
func (w *bitWriter) put(v uint32, n int) {
	w.acc = w.acc<<uint(n) | uint64(v)&(1<<uint(n)-1)
	w.nacc += n
	w.n += n
	for w.nacc >= 8 {
		w.nacc -= 8
		w.buf = append(w.buf, byte(w.acc>>uint(w.nacc)))
	}
	w.acc &= 1<<uint(w.nacc) - 1
}

func (w *bitWriter) putSigned(v int32, n int) { w.put(uint32(v), n) }

func (w *bitWriter) zeros(n int) {
	for ; n >= 32; n -= 32 {
		w.put(0, 32)
	}
	w.put(0, n)
}

func (w *bitWriter) alignByte() {
	if r := w.n % 8; r != 0 {
		w.put(0, 8-r)
	}
}

// appendBits copies all bits of o into w.
func (w *bitWriter) appendBits(o *bitWriter) {
	for _, b := range o.buf {
		w.put(uint32(b), 8)
	}
	if o.nacc > 0 {
		w.put(uint32(o.acc), o.nacc)
	}
}

const (
	maxPartitionOrder = 6
	maxPartitions     = 1 << maxPartitionOrder
)

// Encoder compresses stereo audio into headerless FLAC frames. It keeps its
// scratch buffers between calls; the output depends only on the input. An
// Encoder is not safe for concurrent use.
type Encoder struct {
	shifted         []int32
	res             [maxFixedOrd + 1][]int32
	l, r, mid, side []int32
	frame           []byte
	plans           [4]subPlan // left, right, mid, side
}

// Encode compresses interleaved 16-bit stereo samples into headerless FLAC
// frames of blockSize samples per channel (the last frame may be shorter).
// It is a convenience for a one-off Encoder.
func Encode(samples []int16, blockSize int) ([]byte, error) {
	var e Encoder
	return e.Encode(nil, samples, blockSize)
}

// Encode appends to dst[:0] the FLAC frames for interleaved 16-bit stereo
// samples, blockSize samples per channel per frame (the last frame may be
// shorter). Each channel pair is coded with whichever of left/right,
// left/side, side/right and mid/side is smallest, using constant, verbatim
// or fixed predictor subframes with partitioned Rice residuals.
func (e *Encoder) Encode(dst []byte, samples []int16, blockSize int) ([]byte, error) {
	if len(samples)%channels != 0 {
		return nil, errors.New("flac: odd number of samples for a stereo stream")
	}
	if blockSize < 1 || blockSize > maxBlockSize {
		return nil, errors.New("flac: block size out of range")
	}
	out := dst[:0]
	total := len(samples) / channels
	for start, num := 0, uint64(0); start < total; start, num = start+blockSize, num+1 {
		n := min(blockSize, total-start)
		e.l, e.r, e.mid, e.side = grow(e.l, n), grow(e.r, n), grow(e.mid, n), grow(e.side, n)
		l, r, mid, side := e.l, e.r, e.mid, e.side
		for i := range n {
			a, b := int32(samples[(start+i)*2]), int32(samples[(start+i)*2+1])
			l[i], r[i] = a, b
			mid[i], side[i] = (a+b)>>1, a-b
		}
		sl, sr, sm, ss := &e.plans[0], &e.plans[1], &e.plans[2], &e.plans[3]
		e.plan(sl, l, sampleBits)
		e.plan(sr, r, sampleBits)
		e.plan(sm, mid, sampleBits)
		e.plan(ss, side, sampleBits+1)

		code, a, b := 1, sl, sr
		bestBits := sl.bits + sr.bits
		for _, c := range [...]struct {
			code int
			a, b *subPlan
		}{{8, sl, ss}, {9, ss, sr}, {10, sm, ss}} {
			if nb := c.a.bits + c.b.bits; nb < bestBits {
				code, a, b, bestBits = c.code, c.a, c.b, nb
			}
		}

		e.frame = appendFrameHeader(e.frame[:0], num, n, code)
		w := bitWriter{buf: e.frame, n: len(e.frame) * 8}
		e.write(&w, a)
		e.write(&w, b)
		w.alignByte()
		c := crc16(w.buf)
		w.put(uint32(c), 16)
		e.frame = w.buf
		out = append(out, w.buf...)
	}
	return out, nil
}

// grow returns s resized to n, reallocating only when it is too small.
func grow(s []int32, n int) []int32 {
	if cap(s) < n {
		return make([]int32, n)
	}
	return s[:n]
}

var stdBlockSizes = map[int]int{
	192: 1, 576: 2, 1152: 3, 2304: 4, 4608: 5,
	256: 8, 512: 9, 1024: 10, 2048: 11, 4096: 12, 8192: 13, 16384: 14, 32768: 15,
}

// appendFrameHeader appends a complete frame header including its CRC-8:
// fixed block size, 44.1 kHz, 16 bits per sample.
func appendFrameHeader(dst []byte, frameNum uint64, size, chCode int) []byte {
	code, ok := stdBlockSizes[size]
	if !ok {
		code = 7
		if size <= 256 {
			code = 6
		}
	}
	h := append(dst, 0xff, 0xf8, byte(code<<4|9), byte(chCode<<4|4<<1))
	h = append(h, utf8Number(frameNum)...)
	switch code {
	case 6:
		h = append(h, byte(size-1))
	case 7:
		h = append(h, byte((size-1)>>8), byte(size-1))
	}
	return append(h, crc8(h[len(dst):]))
}

// utf8Number encodes n in the FLAC variant of UTF-8 (up to 36 bits).
func utf8Number(n uint64) []byte {
	if n < 0x80 {
		return []byte{byte(n)}
	}
	nb := 2
	for n >= 1<<(5*nb+1) {
		nb++
	}
	out := make([]byte, nb)
	for i := nb - 1; i > 0; i-- {
		out[i] = 0x80 | byte(n&0x3f)
		n >>= 6
	}
	out[0] = byte(0xff<<(8-nb)) | byte(n)
	return out
}

// Subframe kinds.
const (
	kindConstant = iota
	kindVerbatim
	kindFixed
)

// subPlan is the coding chosen for one channel of a block and its exact
// size in bits. Planning all four channels and writing only the two used
// saves writing the other two.
type subPlan struct {
	x      []int32 // the channel's samples, before removing wasted bits
	bps    int
	wasted int
	kind   int
	order  int
	part   partitioning
	bits   int
}

// plan chooses for x, whose samples need bps bits, the smallest of
// constant, verbatim and fixed-predictor coding.
func (e *Encoder) plan(sp *subPlan, x []int32, bps int) {
	*sp = subPlan{x: x, bps: bps}
	constant, or := true, int32(0)
	for _, v := range x {
		or |= v
		if v != x[0] {
			constant = false
		}
	}
	if or != 0 {
		sp.wasted = bits.TrailingZeros32(uint32(or))
	}
	wasted := sp.wasted
	if constant {
		sp.kind = kindConstant
		sp.bits = subHeaderBits(wasted) + bps - wasted
		return
	}

	y := e.unwasted(x, wasted)
	bp := bps - wasted
	bestOrder := -1 // verbatim
	bestBits := 8 + wasted + len(y)*bp
	var bestPart partitioning
	for order := 0; order <= maxFixedOrd && order < len(y); order++ {
		res := e.residual(y, order)
		part := bestPartitioning(res, len(y), order)
		if nb := 8 + wasted + order*bp + part.bits; nb < bestBits {
			bestOrder, bestBits, bestPart = order, nb, part
		}
	}
	if bestOrder < 0 {
		sp.kind = kindVerbatim
		sp.bits = subHeaderBits(wasted) + len(y)*bp
		return
	}
	sp.kind, sp.order, sp.part = kindFixed, bestOrder, bestPart
	sp.bits = subHeaderBits(wasted) + bestOrder*bp + residualBits(e.res[bestOrder], len(y), bestOrder, &bestPart)
}

// unwasted returns x with its wasted low bits shifted out, in a scratch
// buffer when there are any.
func (e *Encoder) unwasted(x []int32, wasted int) []int32 {
	if wasted == 0 {
		return x
	}
	e.shifted = grow(e.shifted, len(x))
	for i, v := range x {
		e.shifted[i] = v >> wasted
	}
	return e.shifted
}

// write writes the subframe sp plans.
func (e *Encoder) write(w *bitWriter, sp *subPlan) {
	wasted := sp.wasted
	bp := sp.bps - wasted
	switch sp.kind {
	case kindConstant:
		writeSubHeader(w, 0, wasted)
		w.putSigned(sp.x[0]>>wasted, bp)
	case kindVerbatim:
		writeSubHeader(w, 1, wasted)
		for _, v := range sp.x {
			w.putSigned(v>>wasted, bp)
		}
	default:
		y := e.unwasted(sp.x, wasted)
		writeSubHeader(w, 8+sp.order, wasted)
		for _, v := range y[:sp.order] {
			w.putSigned(v, bp)
		}
		writeResidual(w, e.residual(y, sp.order), len(y), sp.order, &sp.part)
	}
}

// subHeaderBits is the size of what writeSubHeader writes.
func subHeaderBits(wasted int) int {
	if wasted == 0 {
		return 8
	}
	return 8 + wasted
}

func writeSubHeader(w *bitWriter, typ, wasted int) {
	w.put(0, 1)
	w.put(uint32(typ), 6)
	if wasted == 0 {
		w.put(0, 1)
		return
	}
	w.put(1, 1)
	w.zeros(wasted - 1)
	w.put(1, 1)
}

// residual computes the fixed predictor residual of the given order.
func (e *Encoder) residual(y []int32, order int) []int32 {
	n := len(y) - order
	if cap(e.res[order]) < n {
		e.res[order] = make([]int32, n)
	}
	res := e.res[order][:n]
	e.res[order] = res
	// Samples fit in 17 bits, so the predictions cannot overflow int32.
	switch order {
	case 0:
		copy(res, y)
	case 1:
		for i := range res {
			res[i] = y[i+1] - y[i]
		}
	case 2:
		for i := range res {
			res[i] = y[i+2] - 2*y[i+1] + y[i]
		}
	case 3:
		for i := range res {
			res[i] = y[i+3] - 3*y[i+2] + 3*y[i+1] - y[i]
		}
	case 4:
		for i := range res {
			res[i] = y[i+4] - 4*y[i+3] + 6*y[i+2] - 4*y[i+1] + y[i]
		}
	}
	return res
}

func zigzag(v int32) uint32 { return uint32(v<<1) ^ uint32(v>>31) }

// partitioning is a chosen Rice partitioning with its estimated bit cost.
type partitioning struct {
	order  int
	params [maxPartitions]uint8
	bits   int
}

// partitionLen is the number of residuals in partition p of 1<<order.
func partitionLen(blockSize, predOrder, order, p int) int {
	cnt := blockSize >> order
	if p == 0 {
		cnt -= predOrder
	}
	return cnt
}

// bestPartitioning picks the partition order and per-partition Rice
// parameters that minimize the estimated residual size.
func bestPartitioning(res []int32, blockSize, predOrder int) partitioning {
	// Largest usable order: blockSize must divide evenly and the first
	// partition must hold at least predOrder samples.
	maxOrder := 0
	for o := 1; o <= maxPartitionOrder; o++ {
		if blockSize&(1<<o-1) != 0 || blockSize>>o < predOrder {
			break
		}
		maxOrder = o
	}
	parts := 1 << maxOrder
	var sums [maxPartitions]uint64
	var cnts [maxPartitions]int
	pos := 0
	for p := range parts {
		cnt := partitionLen(blockSize, predOrder, maxOrder, p)
		var s uint64
		for _, v := range res[pos : pos+cnt] {
			s += uint64(zigzag(v))
		}
		pos += cnt
		sums[p], cnts[p] = s, cnt
	}

	var best, cur partitioning
	best.bits = -1
	for o := maxOrder; o >= 0; o-- {
		n := 1 << o
		total := 6 // method and partition order
		cur.order = o
		for p := range n {
			k, b := bestRice(sums[p], cnts[p])
			cur.params[p] = uint8(k)
			total += b
		}
		if best.bits < 0 || total < best.bits {
			cur.bits = total
			best = cur
		}
		for p := range n / 2 {
			sums[p], cnts[p] = sums[2*p]+sums[2*p+1], cnts[2*p]+cnts[2*p+1]
		}
	}
	return best
}

// bestRice returns the Rice parameter minimizing the estimated size of a
// partition of cnt samples whose zigzagged values sum to sum, and that size
// including the parameter field. The estimate for parameter c is
// cnt*(c+1) + sum>>c, the first minimum over c in 0..30 wins.
//
// The estimate is convex in c: it grows by cnt - ceil((sum>>c)/2) from c to
// c+1, and that step never shrinks as c grows. So the answer is the first c
// whose step is not negative, found by walking from a guess near
// log2(sum/cnt).
func bestRice(sum uint64, cnt int) (k, nbits int) {
	n := uint64(cnt)
	rises := func(c int) bool { // the estimate does not fall from c to c+1
		a := sum >> uint(c)
		return a-a>>1 <= n
	}
	c := 0
	if n > 0 && sum > n {
		c = min(bits.Len64(sum/n)-1, 30)
	}
	for c > 0 && rises(c-1) {
		c--
	}
	for c < 30 && !rises(c) {
		c++
	}
	return c, cnt*(c+1) + int(sum>>uint(c)) + 5
}

// residualBits is the exact size of what writeResidual writes.
func residualBits(res []int32, blockSize, predOrder int, p *partitioning) int {
	paramBits := riceParamBits(p)
	total := 2 + 4
	pos := 0
	for i := range 1 << p.order {
		cnt := partitionLen(blockSize, predOrder, p.order, i)
		k := uint(p.params[i])
		q := 0
		for _, v := range res[pos : pos+cnt] {
			q += int(zigzag(v) >> k)
		}
		total += paramBits + q + cnt*(1+int(k))
		pos += cnt
	}
	return total
}

// riceParamBits is 5 when a parameter needs the escape-free 5-bit field
// (method 1), else 4.
func riceParamBits(p *partitioning) int {
	for _, k := range p.params[:1<<p.order] {
		if k > 14 {
			return 5
		}
	}
	return 4
}

func writeResidual(w *bitWriter, res []int32, blockSize, predOrder int, p *partitioning) {
	paramBits := riceParamBits(p)
	w.put(uint32(paramBits-4), 2) // coding method 0 or 1
	w.put(uint32(p.order), 4)
	pos := 0
	for i := range 1 << p.order {
		cnt := partitionLen(blockSize, predOrder, p.order, i)
		k := int(p.params[i])
		w.put(uint32(k), paramBits)
		for _, v := range res[pos : pos+cnt] {
			u := zigzag(v)
			w.zeros(int(u >> uint(k)))
			w.put(1, 1)
			w.put(u, k)
		}
		pos += cnt
	}
}
