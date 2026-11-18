package chdman

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkCreateDisc times CreateCD with default options on the cue sheets
// listed in CHDMAN_GO_BENCH_CUES, separated by ':', and reports the size of
// the CHD produced.
func BenchmarkCreateDisc(b *testing.B) {
	env := os.Getenv("CHDMAN_GO_BENCH_CUES")
	if env == "" {
		b.Skip("CHDMAN_GO_BENCH_CUES is not set")
	}
	for _, cue := range strings.Split(env, ":") {
		b.Run(filepath.Base(cue), func(b *testing.B) {
			var size int64
			for i := 0; i < b.N; i++ {
				out := filepath.Join(b.TempDir(), "out.chd")
				if _, err := CreateCD(context.Background(), cue, out, CreateOptions{}); err != nil {
					b.Fatal(err)
				}
				st, err := os.Stat(out)
				if err != nil {
					b.Fatal(err)
				}
				size = st.Size()
			}
			b.ReportMetric(float64(size)/1e6, "MB/op")
		})
	}
}
