// Package lzmaenc implements an LZMA encoder for CHD hunks.
//
// It is an encoder only: decoding is left to the standard library and to
// chdman. The package is used by internal/codec and produces raw LZMA streams
// with no header and no end marker.
package lzmaenc
