package chdman

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// The disc benchmarks run on the owner's own images, listed in
// CHDMAN_GO_BENCH_CUES (cue sheets) and CHDMAN_GO_BENCH_ISOS (DVD images),
// each separated by ':'. They skip when both are unset. Workers follow
// GOMAXPROCS, so `go test -cpu 4,16` measures a 4-core and a 16-core
// machine in one run.

type benchImage struct {
	path string
	dvd  bool
}

func benchImages(b *testing.B) []benchImage {
	var imgs []benchImage
	for _, v := range []struct {
		env string
		dvd bool
	}{{"CHDMAN_GO_BENCH_CUES", false}, {"CHDMAN_GO_BENCH_ISOS", true}} {
		if env := os.Getenv(v.env); env != "" {
			for _, p := range strings.Split(env, ":") {
				imgs = append(imgs, benchImage{p, v.dvd})
			}
		}
	}
	if len(imgs) == 0 {
		b.Skip("CHDMAN_GO_BENCH_CUES and CHDMAN_GO_BENCH_ISOS are not set")
	}
	return imgs
}

func benchCreate(img benchImage, out string) (CreateResult, error) {
	opts := CreateOptions{Force: true, Workers: runtime.GOMAXPROCS(0)}
	if img.dvd {
		return CreateDVD(context.Background(), img.path, out, opts)
	}
	return CreateCD(context.Background(), img.path, out, opts)
}

// benchCHD creates a CHD of img with default options, untimed.
func benchCHD(b *testing.B, img benchImage) string {
	b.Helper()
	out := filepath.Join(b.TempDir(), "in.chd")
	if _, err := benchCreate(img, out); err != nil {
		b.Fatal(err)
	}
	return out
}

// BenchmarkCreateDisc times creating each image with default options and
// reports the size of the CHD produced.
func BenchmarkCreateDisc(b *testing.B) {
	for _, img := range benchImages(b) {
		b.Run(filepath.Base(img.path), func(b *testing.B) {
			out := filepath.Join(b.TempDir(), "out.chd")
			for b.Loop() {
				if _, err := benchCreate(img, out); err != nil {
					b.Fatal(err)
				}
			}
			st, err := os.Stat(out)
			if err != nil {
				b.Fatal(err)
			}
			b.ReportMetric(float64(st.Size())/1e6, "MB/op")
		})
	}
}

// BenchmarkVerifyDisc times verifying each image's CHD.
func BenchmarkVerifyDisc(b *testing.B) {
	for _, img := range benchImages(b) {
		b.Run(filepath.Base(img.path), func(b *testing.B) {
			chd := benchCHD(b, img)
			r, err := Open(chd)
			if err != nil {
				b.Fatal(err)
			}
			defer r.Close()
			for b.Loop() {
				if _, err := r.Verify(context.Background(), VerifyOptions{Workers: runtime.GOMAXPROCS(0)}); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

// BenchmarkExtractDisc times extracting each image's CHD back to a cue and
// bin or an ISO.
func BenchmarkExtractDisc(b *testing.B) {
	for _, img := range benchImages(b) {
		b.Run(filepath.Base(img.path), func(b *testing.B) {
			chd := benchCHD(b, img)
			dir := b.TempDir()
			for b.Loop() {
				var err error
				if img.dvd {
					_, err = ExtractDVD(context.Background(), chd, filepath.Join(dir, "out.iso"),
						ExtractOptions{Force: true, Workers: runtime.GOMAXPROCS(0)})
				} else {
					_, err = ExtractCD(context.Background(), chd, filepath.Join(dir, "out.cue"),
						ExtractCDOptions{Force: true, Workers: runtime.GOMAXPROCS(0)})
				}
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
