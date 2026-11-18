package lzmaenc

import (
	"bytes"
	"encoding/binary"
	"io"
	"math/rand"
	"testing"

	"github.com/ulikunitz/xz/lzma"
)

// decodeRaw decodes a raw LZMA stream as chdman does: it synthesizes the
// 13-byte header (lc=3 lp=0 pb=2) and requires the stream to be consumed
// entirely.
func decodeRaw(t *testing.T, stream []byte, size, dictSize int) []byte {
	t.Helper()
	var hdr [13]byte
	hdr[0] = (2*5+0)*9 + 3
	binary.LittleEndian.PutUint32(hdr[1:], uint32(dictSize))
	binary.LittleEndian.PutUint64(hdr[5:], uint64(size))
	in := bytes.NewReader(append(hdr[:], stream...))
	r, err := lzma.ReaderConfig{DictCap: dictSize}.NewReader(in)
	if err != nil {
		t.Fatalf("new reader: %v", err)
	}
	out := make([]byte, size)
	if _, err := io.ReadFull(r, out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if in.Len() != 0 {
		t.Fatalf("decoder left %d of %d stream bytes unconsumed", in.Len(), len(stream))
	}
	return out
}

type stepKind int

const (
	opLit stepKind = iota
	opMatch
	opRep
	opShortRep
)

// step is one hand-written operation. For opLit, n is the literal count; for
// opMatch, a is the distance and n the length; for opRep, a is the rep index
// and n the length.
type step struct {
	kind stepKind
	a, n uint32
}

// run builds a source by replaying ops with its own rep bookkeeping (real
// distances), encodes it with the writer and checks the decoded result.
func run(t *testing.T, ops []step) {
	t.Helper()
	rng := rand.New(rand.NewSource(1))
	var src []byte
	reps := [4]uint32{1, 1, 1, 1}
	copyFrom := func(dist, n uint32) {
		for range n {
			src = append(src, src[len(src)-int(dist)])
		}
	}
	for _, o := range ops {
		switch o.kind {
		case opLit:
			for range o.n {
				src = append(src, byte(rng.Intn(256)))
			}
		case opMatch:
			copyFrom(o.a, o.n)
			reps = [4]uint32{o.a, reps[0], reps[1], reps[2]}
		case opRep:
			d := reps[o.a]
			copyFrom(d, o.n)
			copy(reps[1:o.a+1], reps[:o.a])
			reps[0] = d
		case opShortRep:
			copyFrom(reps[0], 1)
		}
	}

	var w streamWriter
	w.reset(nil, src)
	for _, o := range ops {
		switch o.kind {
		case opLit:
			for range o.n {
				w.literal()
			}
		case opMatch:
			w.match(o.a, o.n)
		case opRep:
			w.rep(int(o.a), o.n)
		case opShortRep:
			w.shortRep()
		}
	}
	stream := w.finish()
	got := decodeRaw(t, stream, len(src), 1<<26)
	if !bytes.Equal(got, src) {
		t.Fatalf("decoded data differs from source (len %d)", len(src))
	}
}

func TestLiteralsOnly(t *testing.T) {
	run(t, []step{{opLit, 0, 300}})
	// Literal after a match uses the byte at rep0 as context; repeat so the
	// state stays in match states across several literals.
	run(t, []step{
		{opLit, 0, 40},
		{opMatch, 17, 5},
		{opLit, 0, 3},
		{opMatch, 30, 4},
		{opLit, 0, 2},
		{opRep, 0, 6},
		{opLit, 0, 5},
		{opShortRep, 0, 0},
		{opLit, 0, 5},
	})
}

func TestMatchLengths(t *testing.T) {
	for _, n := range []uint32{2, 3, 8, 9, 10, 11, 17, 18, 19, 272, 273} {
		// Short matches first so the low and mid length trees are both in use.
		run(t, []step{{opLit, 0, 300}, {opMatch, 299, 3}, {opLit, 0, 1}, {opMatch, 299, n}, {opLit, 0, 1}, {opRep, 0, n}})
	}
}

func TestMatchDistances(t *testing.T) {
	// 1<<20+3 needs alignment bits and direct bits.
	for _, d := range []uint32{1, 2, 3, 4, 5, 6, 7, 8, 127, 128, 129, 255, 256, 16383, 16384, 16385, 1<<20 + 3} {
		run(t, []step{{opLit, 0, d + 5}, {opMatch, d, 7}, {opLit, 0, 2}, {opMatch, d, 3}})
	}
}

func TestRepsRotate(t *testing.T) {
	setup := []step{
		{opLit, 0, 500},
		{opMatch, 100, 3}, {opLit, 0, 1},
		{opMatch, 200, 4}, {opLit, 0, 1},
		{opMatch, 300, 5}, {opLit, 0, 1},
		{opMatch, 400, 6}, {opLit, 0, 1},
	}
	// reps are now 400, 300, 200, 100; each sequence uses a different order.
	for _, seq := range [][]uint32{{0}, {1}, {2}, {3}, {3, 3}, {2, 1, 0, 3}, {1, 2, 3, 0, 2}} {
		ops := append([]step(nil), setup...)
		for _, i := range seq {
			ops = append(ops, step{opRep, i, 4}, step{opLit, 0, 1})
		}
		run(t, ops)
	}
}

func TestShortRep(t *testing.T) {
	run(t, []step{
		{opLit, 0, 20}, {opMatch, 7, 3},
		{opShortRep, 0, 0}, {opShortRep, 0, 0}, {opLit, 0, 1},
		{opShortRep, 0, 0}, {opRep, 0, 2}, {opShortRep, 0, 0},
	})
}

func TestOverlappingMatch(t *testing.T) {
	run(t, []step{{opLit, 0, 1}, {opMatch, 1, 273}, {opMatch, 1, 273}})
	run(t, []step{{opLit, 0, 2}, {opMatch, 2, 273}, {opRep, 0, 273}})
}

func TestResetReuse(t *testing.T) {
	src := bytes.Repeat([]byte("abcdefgh"), 20)
	var w streamWriter
	var first []byte
	for i := range 2 {
		w.reset(nil, src)
		for range 8 {
			w.literal()
		}
		w.match(8, 152)
		out := w.finish()
		if i == 0 {
			first = out
		} else if !bytes.Equal(first, out) {
			t.Fatal("reset does not restore the initial state")
		}
		if !bytes.Equal(decodeRaw(t, out, len(src), 4096), src) {
			t.Fatal("decode mismatch")
		}
	}
}

// TestStateTransitions drives long operation mixes so every state's
// probabilities adapt; a wrong next-state table entry then desynchronizes
// the decoder.
func TestStateTransitions(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	steps := []step{{opLit, 0, 600}, {opMatch, 50, 3}, {opMatch, 90, 3}, {opMatch, 130, 3}, {opMatch, 170, 3}}
	for range 400 {
		switch rng.Intn(5) {
		case 0:
			steps = append(steps, step{opLit, 0, uint32(1 + rng.Intn(3))})
		case 1:
			steps = append(steps, step{opMatch, uint32(1 + rng.Intn(500)), uint32(2 + rng.Intn(20))})
		case 2:
			steps = append(steps, step{opRep, uint32(rng.Intn(4)), uint32(2 + rng.Intn(10))})
		default:
			steps = append(steps, step{opShortRep, 0, 0})
		}
	}
	run(t, steps)
}
