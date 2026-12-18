package lzmadec

import (
	"bytes"
	"errors"
	"io"
	"math/rand"
	"os"
	"testing"

	"github.com/lcmps/chdman-go/internal/lzmaenc"
	"github.com/lcmps/chdman-go/internal/testsupport/testimg"
	"github.com/ulikunitz/xz/lzma"
)

func dictFor(n int) uint32 { return uint32(min(1<<26, max(n, 4096))) }

func randomBytes(n int, seed int64) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func textBytes(n int) []byte {
	words := []string{"the ", "quick ", "brown ", "fox ", "jumps ", "over ", "lazy ", "dog ", "sector ", "\n"}
	rng := rand.New(rand.NewSource(3))
	var b []byte
	for len(b) < n {
		b = append(b, words[rng.Intn(len(words))]...)
	}
	return b[:n]
}

func mixedBytes(tb testing.TB, n int) []byte {
	tb.Helper()
	data, err := os.ReadFile(testimg.ISO(tb, tb.TempDir(), (n+2047)/2048, testimg.Mixed))
	if err != nil {
		tb.Fatal(err)
	}
	return data[:n]
}

// libraryEncode encodes src with ulikunitz/xz and strips the 13-byte header,
// optionally ending the stream with an end marker.
func libraryEncode(t testing.TB, src []byte, marker bool) []byte {
	t.Helper()
	var buf bytes.Buffer
	w, err := lzma.WriterConfig{
		Properties:   &lzma.Properties{LC: 3, LP: 0, PB: 2},
		DictCap:      int(dictFor(len(src))),
		SizeInHeader: !marker,
		Size:         int64(len(src)),
		EOSMarker:    marker,
	}.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write(src); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()[13:]
}

func inputs(t testing.TB) map[string][]byte {
	rep := bytes.Repeat(randomBytes(1000, 5), 20)[:19584]
	return map[string][]byte{
		"one byte":   {42},
		"zeros":      make([]byte, 18816),
		"random":     randomBytes(4096, 1),
		"text":       textBytes(18816),
		"repeated":   rep,
		"mixed":      mixedBytes(t, 18816),
		"pattern":    bytes.Repeat([]byte("ab"), 300),
		"large":      append(randomBytes(1<<19, 9), randomBytes(1<<19, 9)...),
		"small hunk": textBytes(2048),
	}
}

func TestDecodesOwnEncoder(t *testing.T) {
	var d Decoder
	for name, src := range inputs(t) {
		stream := lzmaenc.New(dictFor(len(src))).Encode(nil, src)
		got := make([]byte, len(src))
		if err := d.Decode(got, stream); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if !bytes.Equal(got, src) {
			t.Fatalf("%s: decoded data differs", name)
		}
	}
}

func TestDecodesLibraryStreams(t *testing.T) {
	var d Decoder
	for name, src := range inputs(t) {
		for _, marker := range []bool{false, true} {
			stream := libraryEncode(t, src, marker)
			got := make([]byte, len(src))
			if err := d.Decode(got, stream); err != nil {
				t.Fatalf("%s (marker %v): %v", name, marker, err)
			}
			if !bytes.Equal(got, src) {
				t.Fatalf("%s (marker %v): decoded data differs", name, marker)
			}
		}
	}
}

// TestRejectsBadFraming covers the LZMA_FINISH_END rules chdman applies:
// the whole stream is consumed and it fills the output exactly.
func TestRejectsBadFraming(t *testing.T) {
	src := textBytes(18816)
	stream := lzmaenc.New(dictFor(len(src))).Encode(nil, src)
	var d Decoder
	cases := map[string]struct {
		dst, src []byte
	}{
		"trailing byte":   {make([]byte, len(src)), append(append([]byte{}, stream...), 0)},
		"truncated":       {make([]byte, len(src)), stream[:len(stream)-1]},
		"output too long": {make([]byte, len(src)+1), stream},
		"too short":       {make([]byte, len(src)), stream[:4]},
		"first byte":      {make([]byte, len(src)), append([]byte{1}, stream[1:]...)},
	}
	for name, c := range cases {
		if err := d.Decode(c.dst, c.src); !errors.Is(err, ErrCorrupt) {
			t.Errorf("%s: got %v, want ErrCorrupt", name, err)
		}
	}
	// Output too short: the data runs past the end of dst.
	if err := d.Decode(make([]byte, len(src)-1), stream); !errors.Is(err, ErrCorrupt) {
		t.Errorf("output too short: got %v, want ErrCorrupt", err)
	}
}

func TestDecoderReuseIsIndependent(t *testing.T) {
	a, b := textBytes(18816), randomBytes(18816, 4)
	sa := lzmaenc.New(dictFor(len(a))).Encode(nil, a)
	sb := lzmaenc.New(dictFor(len(b))).Encode(nil, b)
	var d Decoder
	got := make([]byte, len(a))
	if err := d.Decode(got, sa); err != nil {
		t.Fatal(err)
	}
	if err := d.Decode(got, sb); err != nil || !bytes.Equal(got, b) {
		t.Fatalf("second hunk: err %v, equal %v", err, bytes.Equal(got, b))
	}
}

// libraryDecode decodes a raw stream with ulikunitz/xz, the decoder this
// package replaces.
func libraryDecode(src []byte, n int) ([]byte, error) {
	hdr := make([]byte, 13)
	hdr[0] = (2*5+0)*9 + 3
	d := dictFor(n)
	hdr[1], hdr[2], hdr[3], hdr[4] = byte(d), byte(d>>8), byte(d>>16), byte(d>>24)
	for i := range 8 {
		hdr[5+i] = byte(uint64(n) >> (8 * i))
	}
	r, err := lzma.NewReader(bytes.NewReader(append(hdr, src...)))
	if err != nil {
		return nil, err
	}
	out := make([]byte, n)
	if _, err := io.ReadFull(r, out); err != nil {
		return nil, err
	}
	return out, nil
}

// FuzzDecode feeds arbitrary streams: Decode must not panic, and whatever it
// accepts must be what ulikunitz/xz decodes too.
func FuzzDecode(f *testing.F) {
	for _, src := range [][]byte{textBytes(3000), randomBytes(500, 2), make([]byte, 4096)} {
		f.Add(lzmaenc.New(dictFor(len(src))).Encode(nil, src), uint16(len(src)))
		f.Add(libraryEncode(f, src, true), uint16(len(src)))
	}
	f.Fuzz(func(t *testing.T, stream []byte, n uint16) {
		if n == 0 {
			return
		}
		var d Decoder
		got := make([]byte, n)
		if d.Decode(got, stream) != nil {
			return
		}
		want, err := libraryDecode(stream, int(n))
		if err != nil {
			t.Fatalf("accepted a stream the library rejects: %v", err)
		}
		if !bytes.Equal(got, want) {
			t.Fatal("decoded data differs from the library's")
		}
	})
}

func BenchmarkDecode(b *testing.B) {
	src := mixedBytes(b, 18816)
	stream := lzmaenc.New(dictFor(len(src))).Encode(nil, src)
	dst := make([]byte, len(src))
	var d Decoder
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		if err := d.Decode(dst, stream); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkLibraryDecode(b *testing.B) {
	src := mixedBytes(b, 18816)
	stream := lzmaenc.New(dictFor(len(src))).Encode(nil, src)
	b.SetBytes(int64(len(src)))
	b.ReportAllocs()
	for b.Loop() {
		if _, err := libraryDecode(stream, len(src)); err != nil {
			b.Fatal(err)
		}
	}
}
