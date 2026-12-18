package chdman

// Translated from MAME's src/tools/chdman.cpp (BSD-3-Clause, copyright Aaron
// Giles); see NOTICE.

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/lcmps/chdman-go/internal/cdrom"
	"github.com/lcmps/chdman-go/internal/chdwriter"
	"github.com/lcmps/chdman-go/internal/format"
)

// Copy writes the CHD at inPath again as a new CHD at outPath, like chdman
// copy: typically to recompress it with other codecs or another hunk size.
// The logical content, and so the SHA-1s, stay the same.
//
// The input must be a CD or a DVD. Codecs default to chdman's defaults for
// the kind of disc, as in CreateCD and CreateDVD. HunkBytes defaults to the
// input's, and must be a multiple of its unit size and a multiple or a
// factor of its hunk size. Metadata is copied, with CHTR CD metadata
// rewritten as CHT2, as chdman does. Workers sets both the decoding and the
// compression goroutines. The output appears only if the whole run
// succeeds.
func Copy(ctx context.Context, inPath, outPath string, opts CreateOptions) (CreateResult, error) {
	r, err := Open(inPath)
	if err != nil {
		return CreateResult{}, err
	}
	defer r.Close()
	info := r.Info()

	var defaults [4]format.CodecTag
	switch info.Disc {
	case DiscCD:
		defaults = defaultCDCodecs
	case DiscDVD:
		defaults = defaultHDCodecs
	default:
		return CreateResult{}, fmt.Errorf("%w: %s is %v, not a CD or DVD", ErrUnsupportedDiscType, inPath, info.Disc.description())
	}
	codecs, err := parseCodecs(opts.Codecs, defaults)
	if err != nil {
		return CreateResult{}, err
	}
	hunk, err := parseHunkBytes(opts.HunkBytes, info.UnitBytes, info.HunkBytes)
	if err != nil {
		return CreateResult{}, err
	}
	if hunk%info.HunkBytes != 0 && info.HunkBytes%hunk != 0 {
		return CreateResult{}, fmt.Errorf("chdman: hunk size %d bytes is not a whole multiple or factor of the input hunk size %d", hunk, info.HunkBytes)
	}
	meta, err := copyMetadata(r)
	if err != nil {
		return CreateResult{}, err
	}

	workers := workerCount(opts.Workers)
	var res CreateResult
	err = writeOutputAtomically(ctx, outPath, opts.Force, []string{inPath}, func(f *os.File) error {
		// Decode on workers goroutines into a pipe that the writer reads
		// hunk by hunk, in order.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		pr, pw := io.Pipe()
		decoded := make(chan struct{})
		go func() {
			defer close(decoded)
			// A nil error gives the reader io.EOF.
			pw.CloseWithError(copyLogical(ctx, r, pw, workers, nil))
		}()
		raw, sum, err := chdwriter.Write(ctx, f, &pipeSource{r: pr, left: info.LogicalBytes}, chdwriter.Options{
			Codecs:       codecs,
			HunkBytes:    hunk,
			UnitBytes:    info.UnitBytes,
			LogicalBytes: info.LogicalBytes,
			Metadata:     meta,
			Workers:      workers,
			Progress:     opts.Progress,
		})
		// A writer that succeeded has read every byte, so the decoder is
		// done too; one that failed must stop the decoder before waiting.
		// A decoding error reaches the writer through the pipe.
		if err != nil {
			cancel()
			pr.CloseWithError(errCopyDone)
		}
		<-decoded
		res.RawSHA1, res.SHA1 = hex.EncodeToString(raw[:]), hex.EncodeToString(sum[:])
		return err
	})
	if err != nil {
		return CreateResult{}, err
	}
	return res, nil
}

// errCopyDone closes the pipe's read side once the writer is done with it.
var errCopyDone = errors.New("copy finished")

// copyMetadata returns the metadata to write: the input's, with CHTR CD
// tracks rewritten as CHT2 at the end, as do_copy in chdman.cpp does.
func copyMetadata(r *Reader) ([]format.MetadataEntry, error) {
	var out []format.MetadataEntry
	redoCD := false
	for _, m := range r.meta {
		if m.Tag == format.TagCHTR {
			redoCD = true
			continue
		}
		out = append(out, m)
	}
	if redoCD {
		toc, err := r.cdTOC()
		if err != nil {
			return nil, err
		}
		out = append(out, cdrom.Metadata(toc)...)
	}
	return out, nil
}

// pipeSource serves hunks from the logical content read in order from r;
// the last is zero-padded.
type pipeSource struct {
	r    io.Reader
	left uint64
}

func (s *pipeSource) ReadHunk(_ uint32, dst []byte) error {
	n := int(min(uint64(len(dst)), s.left))
	if _, err := io.ReadFull(s.r, dst[:n]); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return err
	}
	s.left -= uint64(n)
	clear(dst[n:])
	return nil
}
