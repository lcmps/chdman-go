package cdrom

import (
	"bytes"
	"math/rand/v2"
	"testing"
)

func testSector(mode byte) []byte {
	rng := rand.New(rand.NewPCG(1, uint64(mode)))
	s := make([]byte, SectorSize)
	for i := range s {
		s[i] = byte(rng.Uint32())
	}
	copy(s, []byte{0x00, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0x00})
	s[modeOffset] = mode
	return s
}

func TestECCGenerateVerify(t *testing.T) {
	for _, mode := range []byte{1, 2} {
		sector := testSector(mode)
		if ECCVerify(sector) {
			t.Fatalf("mode %d: random sector unexpectedly verifies", mode)
		}
		ECCGenerate(sector)
		if !ECCVerify(sector) {
			t.Fatalf("mode %d: generated sector does not verify", mode)
		}
		want := bytes.Clone(sector)

		for _, pos := range []int{16, 100, 2064, eccPOffset, eccQOffset + 5} {
			bad := bytes.Clone(want)
			bad[pos] ^= 0x01
			if ECCVerify(bad) {
				t.Errorf("mode %d: flipping byte %d still verifies", mode, pos)
			}
		}

		ECCClear(sector)
		if ECCVerify(sector) {
			t.Errorf("mode %d: cleared sector verifies", mode)
		}
		if !bytes.Equal(sector[:eccPOffset], want[:eccPOffset]) {
			t.Errorf("mode %d: ECCClear touched data before the ECC area", mode)
		}
		ECCGenerate(sector)
		if !bytes.Equal(sector, want) {
			t.Errorf("mode %d: ECCClear then ECCGenerate did not restore the sector", mode)
		}
	}
}

func TestECCMode2IgnoresHeader(t *testing.T) {
	sector := testSector(2)
	ECCGenerate(sector)
	sector[12] ^= 0xff // address bytes are masked in mode 2
	if !ECCVerify(sector) {
		t.Error("mode 2 ECC should not depend on the header address bytes")
	}
}

// TestECCMatchesReference checks the word-wide parity against MAME's
// byte-at-a-time code on random sectors of every mode byte, valid and
// damaged.
func TestECCMatchesReference(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	for n := range 2000 {
		s := make([]byte, SectorSize)
		for i := range s {
			s[i] = byte(rng.Uint32())
		}
		s[modeOffset] = []byte{0, 1, 2, 3, byte(rng.Uint32())}[n%5]
		got, want := bytes.Clone(s), bytes.Clone(s)
		ECCGenerate(got)
		refECCGenerate(want)
		if !bytes.Equal(got, want) {
			t.Fatalf("sector %d (mode %d): generated parity differs", n, s[modeOffset])
		}
		if !ECCVerify(got) || !refECCVerify(want) {
			t.Fatalf("sector %d: generated parity does not verify", n)
		}
		bad := bytes.Clone(got)
		bad[12+rng.IntN(2340)] ^= byte(1 + rng.IntN(255))
		if ECCVerify(bad) != refECCVerify(bad) {
			t.Fatalf("sector %d: verify of a damaged sector disagrees with the reference", n)
		}
		if ECCVerify(s) != refECCVerify(s) {
			t.Fatalf("sector %d: verify of a random sector disagrees with the reference", n)
		}
	}
}

func BenchmarkECCVerify(b *testing.B) {
	s := testSector(2)
	ECCGenerate(s)
	b.SetBytes(SectorSize)
	for b.Loop() {
		ECCVerify(s)
	}
}

func BenchmarkRefECCVerify(b *testing.B) {
	s := testSector(2)
	ECCGenerate(s)
	b.SetBytes(SectorSize)
	for b.Loop() {
		refECCVerify(s)
	}
}
