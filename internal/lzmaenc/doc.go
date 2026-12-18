// Package lzmaenc implements an LZMA encoder for CHD hunks.
//
// It is an encoder only: decoding is left to github.com/ulikunitz/xz and to
// chdman. The package is used by internal/codec and produces raw LZMA streams
// with no header and no end marker.
package lzmaenc
