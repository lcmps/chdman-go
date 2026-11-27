package lzmaenc

import (
	"bytes"
	"fmt"
	"math/rand"
	"os"
	"testing"

	"github.com/lcmps/chdman-go/internal/format"
	"github.com/lcmps/chdman-go/internal/testsupport/testimg"
)

// dictFor mirrors codec.LZMADictSize, which this package cannot import.
func dictFor(n int) uint32 { return uint32(min(1<<26, max(n, 4096))) }

// roundTrip encodes src with a fresh encoder, checks that it decodes back and
// returns the stream.
func roundTrip(t *testing.T, src []byte, dictSize uint32) []byte {
	t.Helper()
	out := New(dictSize).Encode(nil, src)
	if got := decodeRaw(t, out, len(src), int(dictSize)); !bytes.Equal(got, src) {
		t.Fatalf("decoded data differs from source (len %d)", len(src))
	}
	return out
}

func randomBytes(n int, seed int64) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func textBytes(n int) []byte {
	words := []string{"the ", "quick ", "brown ", "fox ", "jumps ", "over ", "lazy ", "dog ", "sector ", "hunk ", "\n"}
	rng := rand.New(rand.NewSource(3))
	var b []byte
	for len(b) < n {
		b = append(b, words[rng.Intn(len(words))]...)
	}
	return b[:n]
}

func repeatedBlocks(n int) []byte {
	block := randomBytes(1000, 5)
	return bytes.Repeat(block, n/len(block)+1)[:n]
}

// mixedBytes returns the first n bytes of a testimg Mixed ISO, the content
// BenchmarkLZMAHunk in internal/codec compresses.
func mixedBytes(tb testing.TB, n int) []byte {
	tb.Helper()
	data, err := os.ReadFile(testimg.ISO(tb, tb.TempDir(), (n+2047)/2048, testimg.Mixed))
	if err != nil {
		tb.Fatal(err)
	}
	return data[:n]
}

func TestEncodeRoundTrip(t *testing.T) {
	shapes := []struct {
		name string
		gen  func(int) []byte
	}{
		{"zeros", func(n int) []byte { return make([]byte, n) }},
		{"random", func(n int) []byte { return randomBytes(n, 1) }},
		{"text", textBytes},
		{"mixed", func(n int) []byte { return mixedBytes(t, n) }},
		{"repeated", repeatedBlocks},
	}
	for _, s := range shapes {
		for _, n := range []int{1, 2048, 4096, 18816, 19584, 262144} {
			t.Run(fmt.Sprintf("%s/%d", s.name, n), func(t *testing.T) {
				roundTrip(t, s.gen(n), dictFor(n))
			})
		}
	}
}

func TestEncodeIsIndependentOfPreviousHunk(t *testing.T) {
	a := mixedBytes(t, 19584)
	b := textBytes(18816)
	const d = 1 << 16
	e := New(d)
	e.Encode(nil, a)
	got := e.Encode(nil, b)
	want := New(d).Encode(nil, b)
	if !bytes.Equal(got, want) {
		t.Fatal("encoding depends on the previous hunk")
	}
	// The same must hold when dst is reused, and when the previous hunk is
	// identical (so stale match-finder entries would match perfectly).
	dst := e.Encode(nil, b)
	dst = e.Encode(dst, b)
	if !bytes.Equal(dst, want) {
		t.Fatal("encoding the same hunk twice differs")
	}
}

func TestMatchAtDictLimit(t *testing.T) {
	const d = 4096
	block := randomBytes(200, 11)
	src := append(append(append([]byte{}, block...), randomBytes(d-len(block), 12)...), block...)
	atLimit := roundTrip(t, src, d)
	// One byte beyond the dictionary the match must not be used, so the
	// block costs about 200 more bytes.
	src = append(append(append([]byte{}, block...), randomBytes(d-len(block)+1, 12)...), block...)
	beyond := roundTrip(t, src, d)
	if len(atLimit) > len(beyond)-150 {
		t.Fatalf("block at distance %d compressed to %d bytes, at %d to %d; the match at the limit was not used",
			d, len(atLimit), d+1, len(beyond))
	}
}

func TestRunEndsOnLastByte(t *testing.T) {
	for _, run := range []int{2, 3, 4, 273, 274, 1000} {
		src := append(randomBytes(100, 13), bytes.Repeat([]byte{0x5a}, run)...)
		roundTrip(t, src, 4096)
		// A match (not a run) ending on the last byte.
		src = append(randomBytes(300, 14), randomBytes(run, 15)...)
		src = append(src, src[300:]...)
		roundTrip(t, src, 4096)
	}
}

func TestIncompressibleGrowsSafely(t *testing.T) {
	src := randomBytes(18816, 21)
	out := roundTrip(t, src, dictFor(len(src)))
	// Expansion is allowed but must stay small: literals cost just over 8 bits.
	if len(out) > len(src)+len(src)/50 {
		t.Fatalf("random %d bytes grew to %d", len(src), len(out))
	}
}

func TestHunkSizeExtremes(t *testing.T) {
	roundTrip(t, mixedBytes(t, 2048), 4096)
	roundTrip(t, mixedBytes(t, format.MaxHunkBytes), dictFor(format.MaxHunkBytes))
}

func TestEncodeAllocatesNothing(t *testing.T) {
	src := mixedBytes(t, 18816)
	e := New(dictFor(len(src)))
	dst := e.Encode(nil, src)
	allocs := testing.AllocsPerRun(10, func() {
		dst = e.Encode(dst, src)
	})
	if allocs != 0 {
		t.Fatalf("Encode allocated %v times per run", allocs)
	}
}

func TestEncodeIsDeterministic(t *testing.T) {
	src := mixedBytes(t, 19584)
	first := New(dictFor(len(src))).Encode(nil, src)
	for range 3 {
		if got := New(dictFor(len(src))).Encode(nil, src); !bytes.Equal(got, first) {
			t.Fatal("output differs between runs")
		}
	}
}

// TestEncodeAppendsToDstStart checks that Encode overwrites dst rather than
// appending after its contents.
func TestEncodeAppendsToDstStart(t *testing.T) {
	src := textBytes(5000)
	want := New(8192).Encode(nil, src)
	got := New(8192).Encode([]byte("stale contents"), src)
	if !bytes.Equal(got, want) {
		t.Fatal("Encode kept the contents of dst")
	}
}

// streamOf encodes src with the hand-derived operations ops, the reference
// the parser's output is compared against.
func streamOf(src []byte, ops []step) []byte {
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
	return w.finish()
}

// wantParse checks that the encoder parses src into exactly ops.
func wantParse(t *testing.T, src []byte, ops []step) {
	t.Helper()
	got := roundTrip(t, src, dictFor(len(src)))
	if !bytes.Equal(got, streamOf(src, ops)) {
		t.Fatalf("parse of %q differs from %v", src[:min(len(src), 64)], ops)
	}
}

func TestParsePrefersRepWithinOne(t *testing.T) {
	// At 18 rep0 (distance 9) gives "abcdefgh" (8) while distance 18 gives
	// "abcdefgh1" (9): the rep wins.
	wantParse(t, []byte("abcdefgh1"+"abcdefgh2"+"abcdefgh1!"), []step{
		{opLit, 0, 9}, {opMatch, 9, 8}, {opLit, 0, 1}, {opRep, 0, 8}, {opLit, 0, 2},
	})
}

func TestParseLooksAhead(t *testing.T) {
	// At 12 "Qab" matches 3 bytes at distance 4, but at 13 "abcdefgh"
	// matches 8 at distance 13: a literal goes first.
	wantParse(t, []byte("abcdefgh"+"QabW"+"Qabcdefgh!"), []step{
		{opLit, 0, 13}, {opMatch, 13, 8}, {opLit, 0, 1},
	})
}

func TestParseRejectsFarLength3(t *testing.T) {
	for _, tc := range []struct {
		dist  int
		match bool
	}{{maxDistLen3 - 1, true}, {maxDistLen3, false}} {
		// "xyz", zeros, then "xyz" again at dist. The zeros are a literal
		// followed by rep0 runs at distance 1.
		src := append([]byte("xyz"), make([]byte, tc.dist-3)...)
		src = append(src, "xyz"...)
		ops := []step{{opLit, 0, 4}}
		for left := tc.dist - 4; left > 0; {
			n := min(left, matchMax)
			if n < minMatchLen {
				ops = append(ops, step{opLit, 0, uint32(n)})
			} else {
				ops = append(ops, step{opRep, 0, uint32(n)})
			}
			left -= n
		}
		if tc.match {
			ops = append(ops, step{opMatch, uint32(tc.dist), 3})
		} else {
			ops = append(ops, step{opLit, 0, 3})
		}
		wantParse(t, src, ops)
	}
}

func TestParseFindsMatchesInsideMatches(t *testing.T) {
	// "fghij" at 22 occurs at 5 and, nearer, at 16, inside the match at 11.
	wantParse(t, []byte("abcdefghij!"+"abcdefghij?"+"fghij#"), []step{
		{opLit, 0, 11}, {opMatch, 11, 10}, {opLit, 0, 1}, {opMatch, 6, 5}, {opLit, 0, 1},
	})
	// "defgh1!" at 28 occurs in full only at 21, inside the rep at 18.
	wantParse(t, []byte("abcdefgh1"+"abcdefgh2"+"abcdefgh1!"+"defgh1!"), []step{
		{opLit, 0, 9}, {opMatch, 9, 8}, {opLit, 0, 1}, {opRep, 0, 8}, {opLit, 0, 2}, {opMatch, 7, 7},
	})
}

// TestFarShortMatchesCostNoMoreThanLiterals compresses random data, where
// every match is a chance 3-byte match. The output must not exceed plain
// literals: the far ones cost more than the bytes they replace.
func TestFarShortMatchesCostNoMoreThanLiterals(t *testing.T) {
	src := randomBytes(1<<20, 51)
	out := roundTrip(t, src, dictFor(len(src)))
	literals := streamOf(src, []step{{opLit, 0, uint32(len(src))}})
	if len(out) > len(literals) {
		t.Fatalf("random data compressed to %d bytes, plain literals take %d", len(out), len(literals))
	}
}

func BenchmarkEncode(b *testing.B) {
	const hunkBytes = 18816
	src := mixedBytes(b, hunkBytes)
	e := New(dictFor(hunkBytes))
	var dst []byte
	b.ReportAllocs()
	b.SetBytes(hunkBytes)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		dst = e.Encode(dst, src)
	}
	b.ReportMetric(float64(len(dst)), "compressed-B")
}

// zeroRun returns the operations for n zeros after a non-zero byte: one
// literal, then rep0 runs at distance 1, the last shorter than matchMax.
func zeroRun(n int) []step {
	ops := []step{{opLit, 0, 1}}
	for left := n - 1; left > 0; {
		k := min(left, matchMax)
		ops = append(ops, step{opRep, 0, uint32(k)})
		left -= k
	}
	return ops
}

// farRepSource returns far + zeros + "abcdefgh3" + "abcdefgh4" + tail, with
// far = "abcdefgh" + suffix and tail = far + "!". The near blocks leave rep0
// at distance 9, which repeats "abcdefgh" (8 bytes) at the tail, while far
// gives 8+len(suffix) bytes at a distance set by zeros.
func farRepSource(suffix string, zeros int) (src []byte, a int) {
	far := "abcdefgh" + suffix
	src = append([]byte(far), make([]byte, zeros)...)
	a = len(src)
	src = append(src, "abcdefgh3"+"abcdefgh4"+far+"!"...)
	return src, a
}

func farRepOps(suffix string, zeros int, takeRep bool) []step {
	_, a := farRepSource(suffix, zeros)
	ops := []step{{opLit, 0, uint32(len(suffix) + 8)}}
	ops = append(ops, zeroRun(zeros)...)
	ops = append(ops, step{opMatch, uint32(a), 8}, step{opLit, 0, 1}, step{opMatch, 9, 8}, step{opLit, 0, 1})
	if takeRep {
		return append(ops, step{opRep, 0, 8}, step{opLit, 0, uint32(len(suffix) + 1)})
	}
	return append(ops, step{opMatch, uint32(a + 18), uint32(8 + len(suffix))}, step{opLit, 0, 1})
}

func TestParsePrefersRepOverFarLongerMatch(t *testing.T) {
	for _, tc := range []struct {
		suffix  string
		zeros   int
		takeRep bool
	}{
		// Two bytes longer: the rep wins once the match is 513+ back
		// (LzmaEnc.c compares the 0-based distance with 1<<9).
		{"12", 100, false}, // distance 128
		{"12", 600, true},  // distance 628
		{"12", 484, false}, // distance 512
		{"12", 485, true},  // distance 513, 0-based 512
		// Three bytes longer: only when the match is 32769+ back.
		{"123", 600, false},  // distance 629
		{"123", 33000, true}, // distance 33029
	} {
		t.Run(fmt.Sprintf("%s/%d", tc.suffix, tc.zeros), func(t *testing.T) {
			src, _ := farRepSource(tc.suffix, tc.zeros)
			wantParse(t, src, farRepOps(tc.suffix, tc.zeros, tc.takeRep))
		})
	}
}

func TestParseShortensFarMatch(t *testing.T) {
	// "abcdefgh12" at 0, zeros, "abcdefgh1#" at a, then "abcdefgh12!" at
	// a+10. There "abcdefgh1" repeats 10 back and "abcdefgh12" a+10 back.
	// LzmaEnc.c's ChangePair considers the shorter match once the far one
	// is over 128 times farther, (a+9)>>7 > 9, so from a = 1271; the prices
	// must then agree. Prices below are in 1/16 bit, estimated by hand from
	// the probabilities the earlier operations leave.
	for _, tc := range []struct {
		zeros   int
		shorten bool
	}{
		{1260, false}, // a = 1270: ChangePair does not apply
		// a = 1271: the far match (posSlot, 5 direct and 4 align bits, about
		// 345) is cheaper than the near one plus a literal for "2" (about
		// 364).
		{1261, false},
		// a = 2^20+10: the far match needs 15 direct bits, about 505 in all,
		// against the same 364.
		{1 << 20, true},
	} {
		t.Run(fmt.Sprint(tc.zeros), func(t *testing.T) {
			src := append([]byte("abcdefgh12"), make([]byte, tc.zeros)...)
			a := len(src)
			src = append(src, "abcdefgh1#"+"abcdefgh12!"...)
			ops := []step{{opLit, 0, 10}}
			ops = append(ops, zeroRun(tc.zeros)...)
			ops = append(ops, step{opMatch, uint32(a), 9}, step{opLit, 0, 1})
			if tc.shorten {
				ops = append(ops, step{opMatch, 10, 9}, step{opLit, 0, 2})
			} else {
				ops = append(ops, step{opMatch, uint32(a + 10), 10}, step{opLit, 0, 1})
			}
			wantParse(t, src, ops)
		})
	}
}

func TestParseDefersToRepAtNextPosition(t *testing.T) {
	// At 10 "bcdefg" matches 9 back, leaving rep0 = 9. At 18 "Xbcdefg"
	// matches 7 bytes 18 back, and at 19 rep0 repeats "bcdefg", the 6 bytes
	// the match would cover after its first. LzmaEnc.c emits a literal so
	// the rep can follow; here the prices decide. With rep coding still
	// untrained, literal "X" plus the rep (about 275 in 1/16 bit) costs more
	// than the match (about 237), so the match stays.
	wantParse(t, []byte("Xbcdefg#"+"12"+"bcdefg%"+"3"+"Xbcdefg?"), []step{
		{opLit, 0, 10}, {opMatch, 9, 6}, {opLit, 0, 2}, {opMatch, 18, 7}, {opLit, 0, 1},
	})

	// The same shape with the match about 2^20 back, so it needs 15 direct
	// distance bits, and a rep 8406 back:
	//   0       "Xbcdefg#", then 2^20 zeros
	//   s1      "bcdefg%" matches 6 at s1-1 (rep0 = s1-1), then 8400 zeros
	//           that rep0 covers
	//   s2      "bcdefg%?" matches 7 at d = 8407 (rep0 = d), then 8398
	//           zeros that rep0 covers (from s1+8, and rep1 = s1-1 ties)
	//   p       "Xbcdefg!": the match p back gives 7, and at p+1 rep0
	//           repeats "bcdefg"
	// The next match, 6 at d, does not trigger ChangePair's literal:
	// (p-1)>>7 = 8323 is not above d-1. The match costs about 550, literal
	// "X" plus the rep about 434: a literal goes first.
	const z1, z2 = 1 << 20, 8400
	src := append([]byte("Xbcdefg#"), make([]byte, z1)...)
	s1 := len(src)
	src = append(src, "bcdefg%"...)
	src = append(src, make([]byte, z2)...)
	s2 := len(src)
	d := s2 - s1
	src = append(src, "bcdefg%?"...)
	src = append(src, make([]byte, z2-2)...)
	p := len(src)
	if p+1-d != s2 {
		t.Fatalf("layout: rep at p+1 points to %d, want %d", p+1-d, s2)
	}
	src = append(src, "Xbcdefg!"...)
	ops := []step{{opLit, 0, 8}}
	ops = append(ops, zeroRun(z1)...)
	ops = append(ops, step{opMatch, uint32(s1 - 1), 6}, step{opLit, 0, 1})
	for left := z2; left > 0; left -= matchMax {
		ops = append(ops, step{opRep, 0, uint32(min(left, matchMax))})
	}
	ops = append(ops, step{opMatch, uint32(d), 7}, step{opLit, 0, 1})
	for left := z2 - 2; left > 0; left -= matchMax {
		ops = append(ops, step{opRep, 0, uint32(min(left, matchMax))})
	}
	ops = append(ops, step{opLit, 0, 1}, step{opRep, 0, 6}, step{opLit, 0, 1})
	wantParse(t, src, ops)
}

func TestParseCodesRepeatedByteAsShortRep(t *testing.T) {
	// At 3 the byte equals the one at rep0 (distance 1), but the rep covers
	// only that byte. In 1/16 bit: a short rep codes four untrained bits
	// (64), then "d" as a matched literal against "c" in state 9, all
	// untrained (144), 208 in all. A literal "c" costs about 137 (its
	// context saw "b" and "c" already), then "d" about 140: 277. The short
	// rep wins.
	wantParse(t, []byte("abccd"), []step{
		{opLit, 0, 3}, {opShortRep, 0, 1}, {opLit, 0, 1},
	})
}

// lazyEncode is the parser the encoder started from: a rep within one byte
// of the longest match wins, and a literal goes first when the next
// position has a longer match. Later parsers must not do worse.
func lazyEncode(src []byte, dictSize uint32) []byte {
	e := New(dictSize)
	w, mf := &e.w, &e.mf
	w.reset(nil, src)
	mf.reset(src, dictSize)
	longest := func(pos int) (uint32, uint32) {
		length, dist := mf.longest(pos)
		if length == 2 && dist >= maxDistLen2 || length == 3 && dist >= maxDistLen3 {
			return 0, 0
		}
		return length, dist
	}
	for pos := 0; pos < len(src); {
		mainLen, mainDist := longest(pos)
		if repLen, repIndex := e.longestRep(pos); repLen >= minMatchLen && repLen+1 >= mainLen {
			w.rep(repIndex, repLen)
			e.insertRange(pos, int(repLen))
			pos += int(repLen)
			continue
		}
		mf.insert(pos)
		if mainLen < minMatchLen {
			w.literal()
			pos++
			continue
		}
		if nextLen, _ := longest(pos + 1); nextLen > mainLen {
			w.literal()
			pos++
			continue
		}
		w.match(mainDist, mainLen)
		e.insertRange(pos+1, int(mainLen)-1)
		pos += int(mainLen)
	}
	return w.finish()
}

func TestNoLargerThanLazyParser(t *testing.T) {
	for _, s := range []struct {
		name string
		gen  func(int) []byte
	}{
		{"mixed", func(n int) []byte { return mixedBytes(t, n) }},
		{"repeated", repeatedBlocks},
		{"text", textBytes},
	} {
		for _, n := range []int{18816, 19584, 262144} {
			t.Run(fmt.Sprintf("%s/%d", s.name, n), func(t *testing.T) {
				src := s.gen(n)
				got := roundTrip(t, src, dictFor(n))
				lazy := lazyEncode(src, dictFor(n))
				if got := decodeRaw(t, lazy, n, int(dictFor(n))); !bytes.Equal(got, src) {
					t.Fatal("lazy reference does not decode")
				}
				if len(got) > len(lazy) {
					t.Fatalf("%d bytes, lazy parser %d", len(got), len(lazy))
				}
				t.Logf("%d bytes, lazy parser %d", len(got), len(lazy))
			})
		}
	}
}
