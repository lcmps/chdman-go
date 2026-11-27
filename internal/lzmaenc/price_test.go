package lzmaenc

import "testing"

func TestBitPriceMatchesProbability(t *testing.T) {
	const oneBit = 1 << bitPriceShiftBits
	// p = 1024 is probability 1/2 for both values: one bit each, within 2%.
	for b := range uint32(2) {
		got := prices.bitPrice(1024, b)
		if diff := int(got) - oneBit; diff*50 > oneBit || -diff*50 > oneBit {
			t.Errorf("bitPrice(1024, %d) = %d, want %d within 2%%", b, got, oneBit)
		}
	}
	// p is the probability of a 0 bit, out of 2048. At 1920 (15/16) a 0
	// costs about 0.09 bits and a 1 four bits.
	if p0, p1 := prices.bitPrice(1920, 0), prices.bitPrice(1920, 1); p0 >= oneBit/4 || p1 < 3*oneBit || p1 > 5*oneBit {
		t.Errorf("bitPrice(1920, 0/1) = %d/%d, want under %d and about %d", p0, p1, oneBit/4, 4*oneBit)
	}
	if p0, p1 := prices.bitPrice(128, 0), prices.bitPrice(128, 1); p1 >= oneBit/4 || p0 < 3*oneBit {
		t.Errorf("bitPrice(128, 0/1) = %d/%d, want the 1 bit cheaper", p0, p1)
	}
}

// checkPriced compares a summed price with the bytes the range coder used.
// The table rounds each bit's price up by less than one unit, so the price
// may exceed the size by up to one unit per coded bit, plus 2%.
func checkPriced(t *testing.T, total uint64, codedBits int, used int) {
	t.Helper()
	priced := float64(total)
	usedUnits := float64(8*used) * (1 << bitPriceShiftBits)
	if priced < usedUnits*0.98 || priced > usedUnits*1.02+float64(codedBits) {
		t.Fatalf("priced %.0f bits, stream used %d", priced/(1<<bitPriceShiftBits), 8*used)
	}
}

// TestLiteralPriceTracksEncodedSize checks the price helpers against the range
// coder: the summed price of a literal-only stream matches its size.
func TestLiteralPriceTracksEncodedSize(t *testing.T) {
	src := textBytes(20000)
	var w streamWriter
	w.reset(nil, src)
	var total uint64
	for range src {
		total += uint64(w.literalPrice())
		w.literal()
	}
	// Each literal codes an isMatch bit and eight byte bits.
	checkPriced(t, total, 9*len(src), len(w.finish()))
}

func TestShortRepPriceTracksEncodedSize(t *testing.T) {
	// Every byte equals the one before it after the first: a literal, then
	// short reps at distance 1.
	src := make([]byte, 20000)
	var w streamWriter
	w.reset(nil, src)
	w.literal()
	var total uint64
	for range src[1:] {
		total += uint64(w.shortRepPrice())
		w.shortRep()
	}
	// Each short rep codes four bits. The first literal and the flush
	// take a few bytes the prices do not cover.
	checkPriced(t, total, 4*(len(src)-1), len(w.finish())-6)
}
