package crc16

import (
	"math/rand/v2"
	"testing"
)

// bytewise is the plain table-driven CRC Update must match.
func bytewise(crc uint16, t *Table, b []byte) uint16 {
	for _, v := range b {
		crc = crc<<8 ^ t[0][byte(crc>>8)^v]
	}
	return crc
}

func TestVectors(t *testing.T) {
	check := []byte("123456789")
	if got := Update(0xffff, MakeTable(0x1021), check); got != 0x29b1 {
		t.Errorf("CCITT-FALSE = %#04x, want 0x29b1", got)
	}
	if got := Update(0, MakeTable(0x8005), check); got != 0xfee8 {
		t.Errorf("FLAC (UMTS) = %#04x, want 0xfee8", got)
	}
}

func TestMatchesBytewise(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	for _, poly := range []uint16{0x1021, 0x8005} {
		tab := MakeTable(poly)
		for n := range 100 {
			b := make([]byte, n)
			for i := range b {
				b[i] = byte(rng.Uint32())
			}
			init := uint16(rng.Uint32())
			if got, want := Update(init, tab, b), bytewise(init, tab, b); got != want {
				t.Fatalf("poly %#04x, %d bytes: %#04x, want %#04x", poly, n, got, want)
			}
		}
	}
}

func BenchmarkUpdate(b *testing.B) {
	tab := MakeTable(0x1021)
	buf := make([]byte, 4096)
	b.SetBytes(int64(len(buf)))
	for b.Loop() {
		Update(0xffff, tab, buf)
	}
}

func BenchmarkBytewise(b *testing.B) {
	tab := MakeTable(0x1021)
	buf := make([]byte, 4096)
	b.SetBytes(int64(len(buf)))
	for b.Loop() {
		bytewise(0xffff, tab, buf)
	}
}
