package chdman

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/lcmps/chdman-go/internal/chdwriter"
	"github.com/lcmps/chdman-go/internal/format"
	"github.com/lcmps/chdman-go/internal/testsupport/oracle"
	"github.com/lcmps/chdman-go/internal/testsupport/testimg"
)

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func verifyFile(ctx context.Context, path string) error {
	r, err := Open(path)
	if err != nil {
		return err
	}
	defer r.Close()
	_, err = r.Verify(ctx, VerifyOptions{})
	return err
}

func TestCopyDVD(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	iso := testimg.ISO(t, dir, 64, testimg.Mixed)
	src := filepath.Join(dir, "src.chd")
	if _, err := CreateDVD(ctx, iso, src, CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	want := chdInfo(t, src)

	// With the input's own settings the copy is the same file.
	same := filepath.Join(dir, "same.chd")
	if _, err := Copy(ctx, src, same, CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(readFile(t, same), readFile(t, src)) {
		t.Error("default copy differs from the CHD it copies")
	}

	for _, tc := range []struct {
		name string
		opts CreateOptions
	}{
		{"zlib-bigger-hunks", CreateOptions{Codecs: []string{"zlib"}, HunkBytes: 8192}},
		{"smaller-hunks", CreateOptions{HunkBytes: 2048, Workers: 1}},
		{"none", CreateOptions{Codecs: []string{"none"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(dir, tc.name+".chd")
			res, err := Copy(ctx, src, out, tc.opts)
			if err != nil {
				t.Fatal(err)
			}
			got := chdInfo(t, out)
			// An uncompressed CHD stores no hashes.
			compressed := !slices.Equal(tc.opts.Codecs, []string{"none"})
			if compressed && (res.SHA1 != want.SHA1 || res.RawSHA1 != want.RawSHA1 || got.SHA1 != want.SHA1) {
				t.Errorf("SHA-1s changed: got %s/%s, want %s/%s", res.RawSHA1, res.SHA1, want.RawSHA1, want.SHA1)
			}
			if tc.opts.HunkBytes != 0 && got.HunkBytes != tc.opts.HunkBytes {
				t.Errorf("hunk size %d, want %d", got.HunkBytes, tc.opts.HunkBytes)
			}
			if tc.opts.Codecs != nil && !slices.Equal(got.Codecs, tc.opts.Codecs) {
				t.Errorf("codecs %v, want %v", got.Codecs, tc.opts.Codecs)
			}
			if err := verifyFile(ctx, out); err != nil {
				t.Errorf("verify: %v", err)
			}
			back := filepath.Join(dir, tc.name+".iso")
			if _, err := ExtractDVD(ctx, out, back, ExtractOptions{}); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(readFile(t, back), readFile(t, iso)) {
				t.Error("extracted image differs from the original")
			}
		})
	}
}

func TestCopyCD(t *testing.T) {
	ctx := context.Background()
	for _, l := range testimg.Layouts() {
		t.Run(l.Name, func(t *testing.T) {
			dir := t.TempDir()
			cue := testimg.Cue(t, dir, l.Disc)
			src := filepath.Join(dir, "src.chd")
			if _, err := CreateCD(ctx, cue, src, CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			same := filepath.Join(dir, "same.chd")
			if _, err := Copy(ctx, src, same, CreateOptions{}); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(readFile(t, same), readFile(t, src)) {
				t.Error("default copy differs from the CHD it copies")
			}

			out := filepath.Join(dir, "out.chd")
			if _, err := Copy(ctx, src, out, CreateOptions{Codecs: []string{"cdzl"}, HunkBytes: 2448 * 4}); err != nil {
				t.Fatal(err)
			}
			want, got := chdInfo(t, src), chdInfo(t, out)
			if got.SHA1 != want.SHA1 || got.RawSHA1 != want.RawSHA1 {
				t.Errorf("SHA-1s changed: got %s/%s, want %s/%s", got.RawSHA1, got.SHA1, want.RawSHA1, want.SHA1)
			}
			if err := verifyFile(ctx, out); err != nil {
				t.Errorf("verify: %v", err)
			}
		})
	}
}

func TestCopyRejectsHunkSize(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.chd")
	if _, err := CreateDVD(context.Background(), testimg.ISO(t, dir, 8, testimg.Mixed), src, CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, hunk := range []uint32{6144, 1024} { // not a multiple or factor of 4096; not of 2048
		if _, err := Copy(context.Background(), src, filepath.Join(dir, "out.chd"), CreateOptions{HunkBytes: hunk}); err == nil {
			t.Errorf("hunk size %d: no error", hunk)
		}
	}
}

func TestCopyReportsDamagedInput(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	src := filepath.Join(dir, "src.chd")
	if _, err := CreateDVD(ctx, testimg.ISO(t, dir, 256, testimg.Mixed), src, CreateOptions{Codecs: []string{"zlib"}}); err != nil {
		t.Fatal(err)
	}
	data := readFile(t, src)
	data[len(data)-20] ^= 0xff // inside the last hunk's compressed data
	if err := os.WriteFile(src, data, 0o644); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(dir, "out.chd")
	_, err := Copy(ctx, src, out, CreateOptions{Codecs: []string{"lzma"}})
	if !errors.Is(err, ErrCorruptData) {
		t.Fatalf("Copy of a damaged CHD: %v, want ErrCorruptData", err)
	}
	if _, err := os.Stat(out); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("output left behind after a failed copy: %v", err)
	}
}

func TestCopyCancelled(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "src.chd")
	if _, err := CreateDVD(context.Background(), testimg.ISO(t, dir, 512, testimg.Mixed), src, CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var once bool
	_, err := Copy(ctx, src, filepath.Join(dir, "out.chd"), CreateOptions{Progress: func(done, total uint64) {
		if !once {
			once = true
			cancel()
		}
	}})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Copy after cancel: %v, want context.Canceled", err)
	}
}

func TestCopyChdmanAgrees(t *testing.T) {
	oracle.Require(t)
	dir := t.TempDir()
	iso := testimg.ISO(t, dir, 64, testimg.Mixed)
	src := filepath.Join(dir, "src.chd")
	oracle.CreateDVD(t, iso, src, "", 0)
	ours := filepath.Join(dir, "ours.chd")
	if _, err := Copy(context.Background(), src, ours, CreateOptions{Codecs: []string{"zlib", "huff"}, HunkBytes: 8192}); err != nil {
		t.Fatal(err)
	}
	if err := oracle.Verify(t, ours); err != nil {
		t.Errorf("chdman verify of our copy: %v", err)
	}
	theirs := filepath.Join(dir, "theirs.chd")
	if err := oracle.Run(t, "copy", "-i", src, "-o", theirs, "-c", "zlib,huff", "-hs", "8192"); err != nil {
		t.Fatal(err)
	}
	a, b := chdInfo(t, ours), chdInfo(t, theirs)
	if a.SHA1 != b.SHA1 || a.RawSHA1 != b.RawSHA1 || a.HunkBytes != b.HunkBytes || !slices.Equal(a.Codecs, b.Codecs) {
		t.Errorf("copy differs from chdman's: %+v vs %+v", a, b)
	}
}

// TestCopyRewritesCHTR copies a CD whose tracks are in the older CHTR
// metadata, which chdman rewrites as CHT2.
func TestCopyRewritesCHTR(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	// Eight hunks: chdman writes an unreadable map for one to three.
	const frames, frameBytes = 64, 2448
	data := make([]byte, frames*frameBytes)
	for i := range data {
		data[i] = byte(i * 7 / 5)
	}
	src := filepath.Join(dir, "chtr.chd")
	f, err := os.Create(src)
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = chdwriter.Write(ctx, f, &isoSource{r: bytes.NewReader(data), size: int64(len(data))}, chdwriter.Options{
		Codecs:       defaultCDCodecs,
		HunkBytes:    8 * frameBytes,
		UnitBytes:    frameBytes,
		LogicalBytes: uint64(len(data)),
		Metadata: []format.MetadataEntry{{Tag: format.TagCHTR, Flags: format.FlagChecksum,
			Data: []byte("TRACK:1 TYPE:MODE1_RAW SUBTYPE:NONE FRAMES:64\x00")}},
	})
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		t.Fatal(err)
	}

	out := filepath.Join(dir, "out.chd")
	if _, err := Copy(ctx, src, out, CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, m := range chdInfo(t, out).Metadata {
		tags = append(tags, m.Tag)
	}
	if !slices.Equal(tags, []string{"CHT2"}) {
		t.Errorf("metadata tags %v, want [CHT2]", tags)
	}
	if err := verifyFile(ctx, out); err != nil {
		t.Errorf("verify: %v", err)
	}

	t.Run("chdman", func(t *testing.T) {
		oracle.Require(t)
		theirs := filepath.Join(dir, "theirs.chd")
		if err := oracle.Run(t, "copy", "-i", src, "-o", theirs); err != nil {
			t.Fatal(err)
		}
		a, b := chdInfo(t, out), chdInfo(t, theirs)
		if a.SHA1 != b.SHA1 || len(b.Metadata) != 1 || !bytes.Equal(a.Metadata[0].Data, b.Metadata[0].Data) {
			t.Errorf("copy differs from chdman's: sha1 %s vs %s, metadata %+v vs %+v", a.SHA1, b.SHA1, a.Metadata, b.Metadata)
		}
	})
}
