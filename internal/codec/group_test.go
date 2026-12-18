package codec

import (
	"bytes"
	"encoding/binary"
	"math"
	"math/rand"
	"testing"

	"github.com/lcmps/chdman-go/internal/format"
)

// countingCompressor records how often a group calls a codec slot.
type countingCompressor struct {
	output []byte
	calls  int
}

func (c *countingCompressor) Compress(dst, _ []byte) ([]byte, error) {
	c.calls++
	return append(dst[:0], c.output...), nil
}

const groupTestFrames = 8

// dataFrame fills one 2448-byte frame like a data sector: the 12-byte sync
// pattern, then compressible content.
func dataFrame(frame []byte) {
	sync := []byte{0, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0xff, 0}
	copy(frame, sync)
	for i := len(sync); i < 2352; i++ {
		frame[i] = byte(i % 7)
	}
}

// audioFrame fills one frame with big-endian 16-bit stereo sine samples, as a
// CHD stores CD audio. position is the first sample's index in the hunk.
func audioFrame(frame []byte, position int) {
	for i := 0; i+3 < 2352; i += 4 {
		v := int16(12000 * math.Sin(float64(position+i/4)/30))
		frame[i], frame[i+1] = byte(uint16(v)>>8), byte(v)
		frame[i+2], frame[i+3] = byte(uint16(v)>>8), byte(v)
	}
}

// groupTestHunk builds an 8-frame hunk: audioFrames frames of audio at the
// end, data sectors before them.
func groupTestHunk(audioFrames int) []byte {
	hunk := make([]byte, groupTestFrames*2448)
	for f := range groupTestFrames {
		frame := hunk[f*2448 : (f+1)*2448]
		if f >= groupTestFrames-audioFrames {
			audioFrame(frame, f*588)
		} else {
			dataFrame(frame)
		}
	}
	return hunk
}

func TestGroupFLACOnlyRunsWhereItCanHelp(t *testing.T) {
	cdDefault := [4]format.CodecTag{format.CodecCDLZMA, format.CodecCDZlib, format.CodecCDFLAC}
	cases := []struct {
		name        string
		tags        [4]format.CodecTag
		flacSlot    int
		hunk        []byte
		wantFLACRun int
	}{
		{"all data sectors skip FLAC", cdDefault, 2, groupTestHunk(0), 0},
		{"all audio runs FLAC", cdDefault, 2, groupTestHunk(8), 1},
		{"one audio frame among data runs FLAC", cdDefault, 2, groupTestHunk(1), 1},
		{"FLAC as the only codec still runs on data", [4]format.CodecTag{format.CodecCDFLAC}, 0, groupTestHunk(0), 1},
		{"FLAC in the first slot is skipped on data too",
			[4]format.CodecTag{format.CodecCDFLAC, format.CodecCDZlib}, 0, groupTestHunk(0), 0},
		{"generic FLAC is skipped on data unlike audio",
			[4]format.CodecTag{format.CodecZlib, format.CodecFLAC}, 1, groupTestHunk(0), 0},
		{"generic FLAC runs on audio",
			[4]format.CodecTag{format.CodecZlib, format.CodecFLAC}, 1, groupTestHunk(8), 1},
		{"generic FLAC as the only codec runs on data",
			[4]format.CodecTag{format.CodecFLAC}, 0, groupTestHunk(0), 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g, err := NewGroup(tc.tags, groupTestFrames*2448)
			if err != nil {
				t.Fatal(err)
			}
			spy := &countingCompressor{output: []byte{1, 2, 3}}
			g.compressors[tc.flacSlot] = spy
			if _, _, err := g.Best(tc.hunk); err != nil {
				t.Fatal(err)
			}
			if spy.calls != tc.wantFLACRun {
				t.Fatalf("FLAC ran %d times, want %d", spy.calls, tc.wantFLACRun)
			}
		})
	}
}

// A slot that stops running must not disturb which slot number a result gets,
// or the map would point hunks at the wrong codec.
func TestGroupKeepsSlotNumbersWhenFLACIsSkipped(t *testing.T) {
	tags := [4]format.CodecTag{format.CodecCDFLAC, format.CodecCDZlib}
	g, err := NewGroup(tags, groupTestFrames*2448)
	if err != nil {
		t.Fatal(err)
	}
	mapType, data, err := g.Best(groupTestHunk(0))
	if err != nil {
		t.Fatal(err)
	}
	if mapType != 1 {
		t.Fatalf("map type %d, want slot 1 (cdzl)", mapType)
	}
	dec, err := NewDecompressor(format.CodecCDZlib, groupTestFrames*2448)
	if err != nil {
		t.Fatal(err)
	}
	got := make([]byte, groupTestFrames*2448)
	if err := dec.Decompress(got, data); err != nil {
		t.Fatalf("slot 1's data does not decode as cdzl: %v", err)
	}
}

// TestGroupSharedCDWorkMatchesStandalone checks that the work CD codecs
// share in a Group (split, ECC removal, subcode compression) gives every
// slot the bytes a standalone compressor gives, and that nothing carries
// over between hunks: zero and non-zero subcode alternate.
func TestGroupSharedCDWorkMatchesStandalone(t *testing.T) {
	tags := [4]format.CodecTag{format.CodecCDLZMA, format.CodecCDZlib, format.CodecCDFLAC, format.CodecCDZstd}
	const hunkBytes = groupTestFrames * 2448
	g, err := NewGroup(tags, hunkBytes)
	if err != nil {
		t.Fatal(err)
	}
	var alone [4]Compressor
	for i, tag := range tags {
		if alone[i], err = NewCompressor(tag, hunkBytes); err != nil {
			t.Fatal(err)
		}
	}
	var hunks [][]byte
	for _, audio := range []int{0, 3, groupTestFrames} {
		for _, sub := range []bool{false, true, false} {
			h := groupTestHunk(audio)
			if sub {
				for f := range groupTestFrames {
					for i := range 96 {
						h[f*2448+2352+i] = byte(f*31 + i)
					}
				}
			}
			hunks = append(hunks, h)
		}
	}
	for n, h := range hunks {
		mapType, data, err := g.Best(h)
		if err != nil {
			t.Fatal(err)
		}
		// The reference: Best's rule over standalone compressors, with CD
		// FLAC skipped on data hunks as the group does.
		wantType, want := format.CompNone, h
		for i, c := range alone {
			if isDataSectorHunk(h) && tags[i] == format.CodecCDFLAC {
				continue
			}
			out, err := c.Compress(nil, h)
			if err == nil && len(out) < len(want) {
				wantType, want = uint8(i), out
			}
		}
		if mapType != wantType || !bytes.Equal(data, want) {
			t.Fatalf("hunk %d: group chose slot %d (%d bytes), standalone slot %d (%d bytes)", n, mapType, len(data), wantType, len(want))
		}
	}
}

func randomHunk(n int, seed int64) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(seed)).Read(b)
	return b
}

func TestLooksIncompressible(t *testing.T) {
	text := bytes.Repeat([]byte("sector data, hunk map, codec "), 200)[:4096]
	repeated := randomHunk(4096, 2)
	copy(repeated[2048:], repeated[:1024]) // random, but half of it repeats
	cases := []struct {
		name string
		src  []byte
		want bool
	}{
		{"random 4 KiB", randomHunk(4096, 1), true},
		{"random 64 KiB", randomHunk(65536, 1), true},
		{"random below 4 KiB", randomHunk(2048, 1), false},
		{"text", text, false},
		{"random with a repeated block", repeated, false},
		{"zeros", make([]byte, 4096), false},
	}
	for _, c := range cases {
		if got := looksIncompressible(c.src); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestGroupStoresIncompressibleWithoutTrying(t *testing.T) {
	g, err := NewGroup([4]format.CodecTag{format.CodecLZMA, format.CodecZlib}, 4096)
	if err != nil {
		t.Fatal(err)
	}
	spy := &countingCompressor{output: []byte{1}}
	g.compressors[0] = spy
	src := randomHunk(4096, 3)
	mapType, data, err := g.Best(src)
	if err != nil || mapType != format.CompNone || !bytes.Equal(data, src) || spy.calls != 0 {
		t.Fatalf("got type %d, err %v, %d calls; want stored, no calls", mapType, err, spy.calls)
	}
	// A CD group never takes the shortcut: its codecs remove sync and ECC.
	cd, err := NewGroup([4]format.CodecTag{format.CodecCDLZMA}, groupTestFrames*2448)
	if err != nil {
		t.Fatal(err)
	}
	cdSpy := &countingCompressor{output: []byte{1}}
	cd.compressors[0] = cdSpy
	if _, _, err := cd.Best(randomHunk(groupTestFrames*2448, 4)); err != nil || cdSpy.calls != 1 {
		t.Fatalf("CD group: err %v, %d calls, want 1", err, cdSpy.calls)
	}
}

func TestPredictionShrinks(t *testing.T) {
	sine := func(order binary.ByteOrder) []byte {
		b := make([]byte, 4096)
		for i := 0; i+3 < len(b); i += 4 {
			v := uint16(int16(9000 * math.Sin(float64(i)/200)))
			order.PutUint16(b[i:], v)
			order.PutUint16(b[i+2:], v)
		}
		return b
	}
	if !predictionShrinks(sine(binary.LittleEndian)) || !predictionShrinks(sine(binary.BigEndian)) {
		t.Error("audio in either byte order should look predictable")
	}
	if predictionShrinks(randomHunk(4096, 5)) {
		t.Error("random data should not look predictable")
	}
}
