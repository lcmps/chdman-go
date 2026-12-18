# chdman-go

A pure Go library and command-line tool for CD and DVD game images in the CHD v5 format. It creates CHDs from bin/cue and ISO, recompresses them, verifies them, extracts them back, and reads individual sectors without extracting.

- **Compatible:** files work both ways with `chdman` 0.289, with the same SHA-1s.
- **Fast:** faster than chdman at create, verify and extract on every disc measured. See [Performance](#performance).
- **Pure Go:** no cgo and no other programs at runtime.

## Install

```sh
go install github.com/lcmps/chdman-go/cmd/chdman-go@latest
```

As a library:

```sh
go get github.com/lcmps/chdman-go
```

Go 1.27 or newer.

The command is built with a recorded CPU profile (`cmd/chdman-go/default.pgo`), which Go picks up by itself. On an x86-64 processor with AVX2 (Intel Haswell, AMD Excavator or newer, but not every low-end model), building for `v3` makes it a little faster still. A `v3` build does not start on a processor without those instructions:

```sh
GOAMD64=v3 go install github.com/lcmps/chdman-go/cmd/chdman-go@latest
```

A program that imports the library does not get the profile. It can use one of its own, see [Profile-guided optimization](https://go.dev/doc/pgo).

## Command line

Commands and flags follow chdman, so existing habits carry over.

```sh
chdman-go createcd   -i game.cue -o game.chd [-f] [-c codecs] [-hs bytes] [-np n]
chdman-go createdvd  -i game.iso -o game.chd [-f] [-c codecs] [-hs bytes] [-np n]
chdman-go extractcd  -i game.chd -o game.cue [-ob name.bin] [-sb] [-f] [-np n]
chdman-go extractdvd -i game.chd -o game.iso [-f] [-np n]
chdman-go copy       -i game.chd -o new.chd [-f] [-c codecs] [-hs bytes] [-np n]
chdman-go verify     -i game.chd [-np n]
chdman-go info       -i game.chd
```

- `-f` replaces an existing output. Without it nothing is overwritten.
- `-c` takes up to four comma-separated codecs (`zlib`, `zstd`, `lzma`, `huff`, `flac`, `cdzl`, `cdzs`, `cdlz`, `cdfl`) or `none`. The default is chdman's: `cdlz,cdzl,cdfl` for CDs and `lzma,zlib,huff,flac` for DVDs.
- `-hs` is the hunk size in bytes. The defaults are 19584 (eight CD frames) and 4096.
- `-np` is the number of worker goroutines, one per CPU by default (`0`); a negative value is an error. The result never depends on it.
- `extractcd` writes one bin by default and one per track with `-sb`; `-ob` names the bin.
- `copy` writes a CD or DVD CHD again with other codecs or another hunk size, keeping its content and SHA-1s. As in chdman, a CD with the older `CHTR` track metadata gets `CHT2`, which changes its `sha1`. It defaults to the codecs for the disc type and the input's hunk size; a new hunk size must be a multiple or a factor of the old one. chdman's options for copying part of a file or using a parent are not supported.
- A failed or cancelled run leaves no partial output behind. ^C, `SIGTERM` and `SIGHUP` (a closed terminal or a lost SSH session) cancel a run and remove its temporary files.
- Progress is shown on a terminal only, a few updates a second.

Exit codes: `0` success, `1` failure, `2` not verifiable (see below).

## Library

```go
package main

import (
	"context"
	"fmt"
	"log"
	"os"

	"github.com/lcmps/chdman-go"
)

func main() {
	ctx := context.Background()

	// Create a CHD from a cue sheet.
	res, err := chdman.CreateCD(ctx, "game.cue", "game.chd", chdman.CreateOptions{Force: true})
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println("sha1", res.SHA1, "rawsha1", res.RawSHA1)
	for _, w := range res.Warnings { // input data that chdman also loses
		fmt.Printf("warning (%s): %s\n", w.Kind, w.Message)
	}

	// Open it and verify.
	r, err := chdman.Open("game.chd")
	if err != nil {
		log.Fatal(err)
	}
	defer r.Close()

	v, err := r.Verify(ctx, chdman.VerifyOptions{})
	if err != nil {
		log.Fatal(err) // errors.Is(err, chdman.ErrHashMismatch) and friends
	}
	fmt.Println("verify:", v.Status)

	// Read one sector without extracting: the 2048 bytes of user data at
	// logical sector 16, where the ISO 9660 volume descriptor sits.
	buf := make([]byte, 2048)
	if _, err := r.ReadUserData(16, buf, chdman.ReadOptions{}); err != nil {
		log.Fatal(err)
	}
	fmt.Printf("%q\n", buf[1:6]) // "CD001"

	// The tracks of a CD (nil for a DVD), and the whole sector as stored.
	tracks, err := r.Tracks()
	if err != nil {
		log.Fatal(err)
	}
	for _, t := range tracks {
		fmt.Println(t.Number, t.Type, t.Frames, t.StartLBA)
	}
	raw := make([]byte, 2352)
	if _, err := r.ReadSector(0, raw, chdman.ReadOptions{}); err != nil {
		log.Fatal(err)
	}

	// Extract. The output directory must exist.
	if err := os.MkdirAll("out", 0o755); err != nil {
		log.Fatal(err)
	}
	_, err = chdman.ExtractCD(ctx, "game.chd", "out/game.cue", chdman.ExtractCDOptions{SplitBin: true})
	if err != nil {
		log.Fatal(err)
	}

	// Recompress with other codecs; the SHA-1s stay the same.
	_, err = chdman.Copy(ctx, "game.chd", "game-zlib.chd", chdman.CreateOptions{Codecs: []string{"cdzl"}})
	if err != nil {
		log.Fatal(err)
	}
}
```

- `Reader` implements `io.ReaderAt` over the logical content, and `NewReader` opens any `io.ReaderAt`. A `Reader` is safe for concurrent use.
- Long operations take a `context.Context` for cancellation and an optional progress callback. If a `Progress` callback panics, the work stops, temporary files are removed and the panic is raised again in the caller's goroutine.
- Errors wrap sentinels you can test with `errors.Is`: `ErrUnsupportedVersion`, `ErrParentRequired`, `ErrUnsupportedCodec`, `ErrUnsupportedDiscType`, `ErrCorruptData` (the file's content is damaged or truncated), `ErrHashMismatch`, `ErrInvalidCue`, `ErrNoUserData` (a sector with no 2048-byte payload, such as audio) and `ErrShortBuffer`.
- A failure of the underlying reader, such as a network error or a closed file, comes back as itself (`errors.Is(err, os.ErrClosed)` works) and is never reported as corruption, so a flaky share does not mark a good file as bad.
- `Tracks()` returns the tracks of a CD, `nil, nil` for a DVD, and `ErrUnsupportedDiscType` for any other kind of CHD. `Track.Pregap` and `Track.Postgap` are signed: a cue sheet whose `INDEX 00` lies in an earlier `FILE` gives a negative pregap, as in chdman's metadata.
- `Info()` returns copies, so changing its slices does not affect the `Reader`.
- On 32-bit platforms images over 2 GiB read correctly.

## Supported scope

| CHD contents | `info`, `verify` | Extract, copy, sector access |
|---|---|---|
| CD (bin/cue, one or more bins, multitrack, multisession) | yes | yes |
| DVD (ISO) | yes | yes |
| GD-ROM, hard disk | yes | no, an "unsupported disc type" error |
| `avhu` codec, a parent CHD, or below v5 | clear error | clear error |

- Creating takes `.cue` sheets with every sector mode (`MODE1/2048`, `MODE1/2352`, `MODE2/2336`, `MODE2/2352`, `AUDIO`), `INDEX 00`, `PREGAP`, `POSTGAP`, `REM SESSION`, and ISO images for DVDs. It does not take `.toc`, `.gdi` or `.nrg`, and writes no CD+G, GD-ROM, hard disk, LaserDisc or parent CHDs.
- Reading supports `zlib`, `zstd`, `lzma`, `huff`, `flac`, `cdzl`, `cdzs`, `cdlz`, `cdfl`, uncompressed files and self-referencing hunks.
- CDs made by chdman from a `.toc` with subcode, or with `MODE2_FORM_MIX` tracks, can be read, verified and extracted. Subcode cannot be stored in bin/cue and is dropped with a warning.
- A cue sheet is read as bytes by chdman: one that starts with a UTF-8 byte order mark hides its first `FILE` line, and is refused, as chdman does, with an error that says so.
- Parsing ISO 9660 or finding game IDs is out of scope; `ReadUserData` gives you the sectors to do it with.

## Differences from chdman

- **Exit code 2: not verifiable.** chdman writes all-zero hashes for `-c none` files, and its `verify` quietly succeeds on them. chdman-go reports them as not verifiable, with its own exit code `2`, because a check that checked nothing should not look like a pass. In the library this is `VerifyNotVerifiable` with a nil error.
- **Warnings when chdman silently loses data.** Some inputs make chdman drop or overwrite data without a word: extra bytes at the end of a bin, a `REM LEAD-OUT` in a single-bin multisession cue, a bin that no track uses, and more. chdman-go gives chdman's exact result and hashes in every such case, so that the files stay interchangeable, and tells you. The CLI prints a warning and the library returns structured `Warning` values (`WarnTrailingBytesDropped`, `WarnFramesOverwritten`, `WarnOffsetTruncated`, `WarnFileUnused`, `WarnFramesDropped`, `WarnSubcodeOmitted`, `WarnTrackDataRepeated`). `WarnTrackDataRepeated` covers a cue sheet where `FILE a` holds tracks 1 and 2 and `FILE b` holds track 3: chdman reads all of `a.bin` from the start for track 2, so the disc repeats track 1's data, and chdman-go does the same. Warnings never change the output.
- **Valid maps for files of one to three hunks.** chdman 0.289 sizes the buffer of its compressed map without the Huffman tree it then exports (`chd.cpp:2175-2176`), so for some files of one to three hunks it writes a garbled map that neither chdman nor chdman-go can read back, although the header hashes are right. chdman-go always writes a valid map, so a tiny ISO or a one-track CD comes out readable, and chdman verifies it.
- **Sector addressing in pregaps.** `ReadSector` and `ReadUserData` use logical addresses by default, the disc positions that file systems use; set `ReadOptions{Physical: true}` to count frames as stored, as `extractcd` does. An address inside a track's pregap belongs to the track that owns the pregap, and a pregap that is not stored, or a postgap, reads as zeros. chdman's `logical_to_chd_lba` assigns those addresses to the previous track instead. No chdman command uses that path, so hashes and extraction match regardless.
- **Reference version and multisession.** Compatibility is with chdman 0.289 (`mame-tools 0.289`), not newer releases: the LZMA level is 8, as 0.289 uses, and no `CHSE` session entries are written. Files from newer chdman that hold `CHSE` entries still open, verify and extract, with those entries ignored. A CHD does not record lead-in and lead-out, so on a multisession disc the sector addresses of later sessions may not come out exactly as the cue sheet gave them, and every track reports session 1. 0.289 behaves the same way. Create, extract and create again keeps both hashes for ordinary inputs, but not `sha1` for tracks whose `INDEX 00` equals `INDEX 01` (multisession ones included) or for `MODE2_FORM_MIX`, and `rawsha1` also changes for tracks with subcode. chdman behaves the same, and chdman-go's round trip matches chdman's own.

## Performance

chdman-go and chdman 0.289 on three games, with default options. Measured on one laptop (AMD Ryzen 7 PRO 4750U: 8 cores, 16 threads; Linux; NVMe SSD). Each create and copy run starts after a pause of 45 seconds, so that heat from the run before does not slow it; verify and extract times are the median of three runs on the CDs and one on the DVD. Your numbers will differ.

| Disc | Contents |
|---|---|
| PS1 game | 688 MB: one data track and two audio tracks |
| PS2 CD game | 639 MB: one data track |
| PS2 DVD game | 4.44 GB ISO |

With every core, the default for both tools:

| | PS1: chdman | PS1: chdman-go | PS2 CD: chdman | PS2 CD: chdman-go | PS2 DVD: chdman | PS2 DVD: chdman-go |
|---|---|---|---|---|---|---|
| Create | 15.4 s | **9.8 s** | 14.3 s | **8.9 s** | 144 s | **86 s** |
| Verify | 23.5 s | **2.3 s** | 21.1 s | **2.4 s** | 100 s | **12.4 s** |
| Extract | 19.8 s | **2.7 s** | 18.0 s | **2.8 s** | 79 s | **13.1 s** |
| Copy to `cdzl` / `zlib` | 21.4 s | **4.2 s** | 23.9 s | **3.9 s** | 117 s | **26.4 s** |
| CHD size | 461.17 MB | 459.90 MB | 451.51 MB | 456.30 MB | 3,454.4 MB | 3,468.1 MB |

With 4 workers (`-np 4`). chdman's verify and extract use one core either way:

| | PS1: chdman | PS1: chdman-go | PS2 CD: chdman | PS2 CD: chdman-go | PS2 DVD: chdman | PS2 DVD: chdman-go |
|---|---|---|---|---|---|---|
| Create | 34.3 s | **19.1 s** | 33.4 s | **17.7 s** | 320 s | **179 s** |
| Verify | 23.5 s | **5.9 s** | 21.1 s | **5.9 s** | 100 s | **30.9 s** |
| Extract | 19.8 s | **5.9 s** | 18.0 s | **6.1 s** | 79 s | **30.8 s** |

`rawsha1` and `sha1` match chdman's on all three discs. chdman verifies and extracts chdman-go's files, and chdman-go verifies and extracts chdman's.

Where the speed comes from:

- **Own LZMA and deflate encoders and LZMA decoder,** written for small CHD hunks. The LZMA encoder uses LZMA's fast mode where chdman uses its slower normal mode, which is why chdman-go's files are within about 1% of chdman's size, larger on two discs and smaller on one. The deflate encoder keeps its tables from hunk to hunk and moves quickly through data it cannot compress.
- **Codecs that cannot help are skipped.** CD FLAC is not run on data sectors, FLAC is not run on DVD hunks that do not look like audio, and DVD hunks that look like random data are stored without trying any codec. The two DVD rules were chosen from every codec's results on real discs and together cost about 0.01% of size.
- **Work is shared and parallel.** The CD codecs share each hunk's sector split, ECC check and subcode compression, and verify, extract and copy decode on every core while chdman decodes on one. Checksums and CD error-correction codes are computed eight bytes at a time.

## Development

```sh
make test            # go test ./...
make release-check   # vet, tests that fail instead of skipping, CGO_ENABLED=0 build, no cgo outside the standard library, race detector
```

`release-check` needs `chdman` 0.289 and `flac` on `PATH` (the FLAC encoder test skips without `flac`, and any skip fails the check), and a C toolchain for the race detector, which is a test-time instrument only. It runs for several minutes, so the target passes `-timeout 30m`. Two multi-gigabyte tests (`TestCreateCDPreviousTrackSizeWraps`, `TestCreateDVDOver4GiB`) and the sparse compatibility cells are skipped under `-race` and run in the plain pass.

The compatibility tests in `compat/` need `chdman` 0.289 on `PATH`. They skip with a message otherwise, and fail when `CHDMAN_GO_RELEASE=1`. Test images are generated, so no game data is in the repository. `go test -short` skips the multi-gigabyte cells.

To run the same compatibility checks on your own discs, point `CHDMAN_GO_REAL_IMAGES` at a directory. Every `.cue` and `.iso` in it and its subdirectories is used, except in directories whose names start with a dot. Each disc is created with both tools, and both files are verified and extracted by both tools. The test writes about three times the disc's size, so set `TMPDIR` to a disk with room.

```sh
CHDMAN_GO_REAL_IMAGES=/path/to/discs go test -run 'RealImages' -timeout 2h ./compat
```

The disc benchmarks time create, verify and extract on your own images, listed in `CHDMAN_GO_BENCH_CUES` and `CHDMAN_GO_BENCH_ISOS`, separated by `:`. They use one worker per `GOMAXPROCS`, so `-cpu` compares core counts:

```sh
CHDMAN_GO_BENCH_ISOS=/path/game.iso go test -run '^$' -bench Disc -benchtime 1x -cpu 4,16 .
```

After a change to the hot loops, record the command's profile again with the same benchmarks, on a CD and a DVD. `-trimpath` keeps local paths out of it:

```sh
CHDMAN_GO_BENCH_CUES=/path/game.cue CHDMAN_GO_BENCH_ISOS=/path/game.iso go test -trimpath -run '^$' -bench Disc -benchtime 1x -cpuprofile cmd/chdman-go/default.pgo .
```

## License

BSD 3-Clause, see `LICENSE`. Parts are translated from MAME and keep MAME's notice, see `NOTICE`.
