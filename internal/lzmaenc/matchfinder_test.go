package lzmaenc

import (
	"bytes"
	"math"
	"math/rand"
	"testing"
)

// insertBefore registers every position below end with the finder.
func insertBefore(mf *matchFinder, end int) {
	for i := 0; i < end; i++ {
		mf.insert(i)
	}
}

func TestLongestFindsKnownMatch(t *testing.T) {
	src := []byte("abcdefghxyzabcdefghQ")
	var mf matchFinder
	mf.reset(src, 1<<20)
	insertBefore(&mf, 11)
	length, dist := mf.longest(11)
	if length != 8 || dist != 11 {
		t.Fatalf("longest(11) = (%d, %d), want (8, 11)", length, dist)
	}
}

func TestLongestPrefersNearerOfEqualLength(t *testing.T) {
	src := []byte("abcdXabcdYabcdZ")
	var mf matchFinder
	mf.reset(src, 1<<20)
	insertBefore(&mf, 10)
	length, dist := mf.longest(10)
	if length != 4 || dist != 5 {
		t.Fatalf("longest(10) = (%d, %d), want (4, 5)", length, dist)
	}
}

func TestLongestPrefersLongerOverNearer(t *testing.T) {
	src := []byte("abcdeFabcXabcdeG" + "abcdeH")
	var mf matchFinder
	mf.reset(src, 1<<20)
	insertBefore(&mf, 16)
	length, dist := mf.longest(16)
	if length != 5 || dist != 6 {
		t.Fatalf("longest(16) = (%d, %d), want (5, 6)", length, dist)
	}
}

func TestLongestRespectsDictSize(t *testing.T) {
	const gap = 5000
	src := append([]byte("abcd"), bytes.Repeat([]byte{0xff}, gap)...)
	pos := len(src)
	src = append(src, "abcd!"...)
	for _, tc := range []struct {
		dictSize   uint32
		wantLength uint32
	}{
		{uint32(pos), 4},
		{uint32(pos) - 1, 0},
	} {
		var mf matchFinder
		mf.reset(src, tc.dictSize)
		insertBefore(&mf, pos)
		length, dist := mf.longest(pos)
		if length != tc.wantLength || (length != 0 && dist != uint32(pos)) {
			t.Errorf("dictSize %d: longest = (%d, %d), want length %d dist %d",
				tc.dictSize, length, dist, tc.wantLength, pos)
		}
	}
}

func TestLongestStopsAtInputEnd(t *testing.T) {
	src := []byte("abcabcab")
	var mf matchFinder
	mf.reset(src, 1<<20)
	insertBefore(&mf, 3)
	length, dist := mf.longest(3)
	if length != 5 || dist != 3 {
		t.Fatalf("longest(3) = (%d, %d), want (5, 3)", length, dist)
	}
}

func TestLongestCapsAtMatchMax(t *testing.T) {
	src := bytes.Repeat([]byte{'a'}, 1000)
	var mf matchFinder
	mf.reset(src, 1<<20)
	mf.insert(0)
	length, dist := mf.longest(1)
	if length != matchMax || dist != 1 {
		t.Fatalf("longest(1) = (%d, %d), want (%d, 1)", length, dist, matchMax)
	}
}

func TestLongestNoMatchNearEnd(t *testing.T) {
	src := []byte("abcab")
	var mf matchFinder
	mf.reset(src, 1<<20)
	insertBefore(&mf, 4)
	// Only two bytes remain at position 3, too few to hash.
	if length, _ := mf.longest(3); length != 0 {
		t.Fatalf("longest(3) length = %d, want 0", length)
	}
	if length, _ := mf.longest(4); length != 0 {
		t.Fatalf("longest(4) length = %d, want 0", length)
	}
}

// TestLongestMatchesBruteForce checks chain following against an exhaustive
// search. The inputs are short enough that neither the chain depth nor the
// nice length can cut the search off, so the result must be exact.
func TestLongestMatchesBruteForce(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	for iter := 0; iter < 200; iter++ {
		src := make([]byte, 40)
		for i := range src {
			src[i] = byte('a' + rng.Intn(3))
		}
		var mf matchFinder
		mf.reset(src, 1<<20)
		for pos := range src {
			var wantLen, wantDist uint32
			for cand := pos - 1; cand >= 0; cand-- {
				n := 0
				for pos+n < len(src) && src[cand+n] == src[pos+n] {
					n++
				}
				if n >= 3 && uint32(n) > wantLen {
					wantLen, wantDist = uint32(n), uint32(pos-cand)
				}
			}
			length, dist := mf.longest(pos)
			if length != wantLen || dist != wantDist {
				t.Fatalf("src %q pos %d: got (%d, %d), want (%d, %d)",
					src, pos, length, dist, wantLen, wantDist)
			}
			mf.insert(pos)
		}
	}
}

func TestResetForgetsPreviousHunk(t *testing.T) {
	// The second hunk has the same content but nothing inserted yet, so any
	// match found can only come from stale entries of the first hunk.
	a := []byte("abcabcabcabcabcabc")
	b := append([]byte(nil), a...)
	var mf matchFinder
	mf.reset(a, 1<<20)
	insertBefore(&mf, len(a))
	mf.reset(b, 1<<20)
	for pos := range b {
		if length, dist := mf.longest(pos); length != 0 {
			t.Fatalf("pos %d: stale match (%d, %d) from previous hunk", pos, length, dist)
		}
	}
}

func TestResetForgetsPreviousHunkAfterBaseOverflow(t *testing.T) {
	a := bytes.Repeat([]byte("abc"), 20)
	b := bytes.Repeat([]byte("abcdefghijklmnopqrstuvwxyz"), 10)
	var mf matchFinder
	mf.base = math.MaxInt32 - 100
	mf.reset(a, 1<<20)
	insertBefore(&mf, len(a))
	mf.reset(b, 1<<20) // base would pass MaxInt32: tables must be cleared
	if mf.base <= 0 || mf.base > math.MaxInt32-int32(len(b)) {
		t.Fatalf("base = %d after overflow, want a small positive value", mf.base)
	}
	if length, dist := mf.longest(0); length != 0 {
		t.Fatalf("stale match (%d, %d) after overflow", length, dist)
	}
	// The finder must still work on the new hunk.
	insertBefore(&mf, 26)
	if length, dist := mf.longest(26); length != uint32(len(b)-26) || dist != 26 {
		t.Fatalf("longest(26) = (%d, %d), want (%d, 26)", length, dist, len(b)-26)
	}
}

func TestFindListsLongerFartherPairs(t *testing.T) {
	// At 9 the nearest "abc" (dist 4) gives 3 bytes, the farther "abcd"
	// (dist 9) gives 4. A third, shorter candidate adds no pair.
	src := []byte("abcdX" + "abcY" + "abcdQ")
	var mf matchFinder
	mf.reset(src, 1<<20)
	insertBefore(&mf, 9)
	got := mf.find(9, nil)
	want := []pair{{3, 4}, {4, 9}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("find(9) = %v, want %v", got, want)
	}
}
