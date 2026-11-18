package codec_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/lcmps/chdman-go"
	"github.com/lcmps/chdman-go/internal/testsupport/oracle"
	"github.com/lcmps/chdman-go/internal/testsupport/testimg"
)

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// TestCdlzAcceptedByChdman has chdman verify and extract CHDs whose hunks use
// the LZMA codec, for CD (cdlz) and DVD (lzma) media.
func TestCdlzAcceptedByChdman(t *testing.T) {
	oracle.Require(t)
	for _, shape := range []struct {
		name string
		s    testimg.Shape
	}{{"mixed", testimg.Mixed}, {"repeated", testimg.Repeated}} {
		t.Run("cd-"+shape.name, func(t *testing.T) {
			dir := t.TempDir()
			cue := testimg.Cue(t, dir, testimg.Disc{Tracks: []testimg.Track{{Mode: "MODE1/2352", Frames: 40, Shape: shape.s}}})
			chd := filepath.Join(dir, "out.chd")
			if _, err := chdman.CreateCD(context.Background(), cue, chd, chdman.CreateOptions{Codecs: []string{"cdlz"}}); err != nil {
				t.Fatal(err)
			}
			if err := oracle.Verify(t, chd); err != nil {
				t.Fatal(err)
			}
			outDir := t.TempDir()
			oracle.ExtractCD(t, chd, filepath.Join(outDir, "x.cue"), false)
			want := mustRead(t, filepath.Join(dir, "disc.bin"))
			if got := mustRead(t, filepath.Join(outDir, "x.bin")); !bytes.Equal(got, want) {
				t.Error("extracted bin differs from the original")
			}
		})
		t.Run("dvd-"+shape.name, func(t *testing.T) {
			dir := t.TempDir()
			iso := testimg.ISO(t, dir, 64, shape.s)
			chd := filepath.Join(dir, "out.chd")
			if _, err := chdman.CreateDVD(context.Background(), iso, chd, chdman.CreateOptions{Codecs: []string{"lzma"}}); err != nil {
				t.Fatal(err)
			}
			if err := oracle.Verify(t, chd); err != nil {
				t.Fatal(err)
			}
			out := filepath.Join(t.TempDir(), "x.iso")
			oracle.ExtractDVD(t, chd, out)
			if !bytes.Equal(mustRead(t, out), mustRead(t, iso)) {
				t.Error("extracted iso differs from the original")
			}
		})
	}
}
