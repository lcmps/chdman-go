package flac

import (
	"math/rand/v2"
	"testing"
)

// bestRiceScan is the exhaustive search bestRice replaces.
func bestRiceScan(sum uint64, cnt int) (k, nbits int) {
	nbits = -1
	for c := 0; c <= 30; c++ {
		b := cnt*(c+1) + int(sum>>uint(c))
		if nbits < 0 || b < nbits {
			k, nbits = c, b
		}
		if sum>>uint(c) == 0 {
			break
		}
	}
	return k, nbits + 5
}

func TestBestRiceMatchesScan(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	check := func(sum uint64, cnt int) {
		k, b := bestRice(sum, cnt)
		wk, wb := bestRiceScan(sum, cnt)
		if k != wk || b != wb {
			t.Fatalf("bestRice(%d, %d) = %d, %d; want %d, %d", sum, cnt, k, b, wk, wb)
		}
	}
	for cnt := 0; cnt <= 70; cnt++ {
		for sum := uint64(0); sum < 5000; sum++ {
			check(sum, cnt)
		}
	}
	for range 200000 {
		cnt := rng.IntN(65536)
		check(rng.Uint64()>>uint(rng.IntN(64)), cnt)
		check(uint64(cnt)<<uint(rng.IntN(20))+uint64(rng.IntN(1000)), cnt)
	}
}
