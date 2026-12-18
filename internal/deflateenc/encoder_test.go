package deflateenc

import (
	"bytes"
	"compress/flate"
	"io"
	"math/rand/v2"
	"testing"
)

func inflate(t *testing.T, comp []byte, n int) []byte {
	t.Helper()
	r := flate.NewReader(bytes.NewReader(comp))
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatalf("inflate: %v", err)
	}
	if len(out) != n {
		t.Fatalf("inflated %d bytes, want %d", len(out), n)
	}
	return out
}

// samples returns inputs of the kinds CHD hunks hold.
func samples() map[string][]byte {
	rng := rand.New(rand.NewPCG(5, 6))
	m := map[string][]byte{}
	m["empty"] = nil
	m["one"] = []byte{7}
	m["two"] = []byte{7, 7}
	m["zeros"] = make([]byte, 19584)
	random := make([]byte, 4096)
	for i := range random {
		random[i] = byte(rng.Uint32())
	}
	m["random"] = random
	text := bytes.Repeat([]byte("the quick brown fox jumps over the lazy dog. "), 500)
	m["text"] = text
	// Small alphabet with structure: long and short matches, near and far.
	mixed := make([]byte, 70000)
	for i := range mixed {
		switch {
		case i > 300 && rng.IntN(4) == 0:
			mixed[i] = mixed[i-1-rng.IntN(300)]
		case i > 40000 && rng.IntN(3) == 0:
			mixed[i] = mixed[i-32768+rng.IntN(10)]
		default:
			mixed[i] = byte(rng.IntN(12))
		}
	}
	m["mixed"] = mixed
	// A 96-byte CD subcode-like pattern.
	sub := make([]byte, 96*8)
	for i := range sub {
		if i%96 < 12 {
			sub[i] = byte(i / 96)
		}
	}
	m["subcode"] = sub
	return m
}

func TestRoundTrip(t *testing.T) {
	e := New()
	var dst []byte
	for range 2 { // second pass reuses tables across hunks
		for name, src := range samples() {
			dst = e.Encode(dst, src)
			if got := inflate(t, dst, len(src)); !bytes.Equal(got, src) {
				t.Fatalf("%s: round trip differs", name)
			}
		}
	}
}

func TestRoundTripRandomized(t *testing.T) {
	rng := rand.New(rand.NewPCG(9, 10))
	e := New()
	var dst []byte
	for n := range 3000 {
		size := rng.IntN(20000)
		alpha := 1 + rng.IntN(256)
		src := make([]byte, size)
		for i := range src {
			if i > 0 && rng.IntN(3) == 0 {
				src[i] = src[rng.IntN(i)]
			} else {
				src[i] = byte(rng.IntN(alpha))
			}
		}
		dst = e.Encode(dst, src)
		if got := inflate(t, dst, len(src)); !bytes.Equal(got, src) {
			t.Fatalf("case %d (size %d, alphabet %d): round trip differs", n, size, alpha)
		}
	}
}

func TestTableRebase(t *testing.T) {
	e := New()
	e.base = 1<<31 - 30000 // force the next hunks to wrap and clear
	src := bytes.Repeat([]byte("abcabcabd"), 2000)
	var dst []byte
	for range 3 {
		dst = e.Encode(dst, src)
		if got := inflate(t, dst, len(src)); !bytes.Equal(got, src) {
			t.Fatal("round trip differs after rebase")
		}
	}
}

func TestMinimumRedundancy(t *testing.T) {
	a := []uint32{1, 1, 2, 3, 5, 8}
	minimumRedundancy(a)
	want := []uint32{5, 5, 4, 3, 2, 1}
	for i := range a {
		if a[i] != want[i] {
			t.Fatalf("lengths %v, want %v", a, want)
		}
	}
}

func TestLengthLimit(t *testing.T) {
	// Fibonacci frequencies give a degenerate tree far deeper than 15.
	var freq [numLitLen]uint32
	a, b := uint32(1), uint32(1)
	for i := range 30 {
		freq[i] = a
		a, b = b, a+b
	}
	var h huffScratch
	var lens [numLitLen]uint8
	h.buildLengths(freq[:], lens[:], maxCodeBits)
	kraft := 0
	for _, l := range lens {
		if l > maxCodeBits {
			t.Fatalf("length %d over the limit", l)
		}
		if l != 0 {
			kraft += 1 << (maxCodeBits - l)
		}
	}
	if kraft != 1<<maxCodeBits {
		t.Fatalf("code is not complete: kraft sum %d, want %d", kraft, 1<<maxCodeBits)
	}
}
